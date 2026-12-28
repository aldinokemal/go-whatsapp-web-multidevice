package whatsapp

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waWa6"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// DeviceInstance bundles a WhatsApp client with device metadata and scoped storage.
type DeviceInstance struct {
	ensureMu        sync.Mutex // serialize lazy client creation without blocking other slots
	purgeAccount    string     // Confirmed partition for purge retries, guarded by ensureMu.
	loginLock       chan struct{}
	socketsDone     chan struct{}
	mu              sync.RWMutex
	id              string
	client          *whatsmeow.Client
	contacts        chatContactInfoGetter
	msgSecrets      store.MsgSecretStore
	lid             types.JID
	calls           *VoiceCalls // belongs to this exact client, including across startup adoption
	chatStorageRepo domainChatStorage.IChatStorageRepository
	state           domainDevice.DeviceState
	displayName     string
	isBusiness      bool   // Captured with the confirmed account, never read from a pairing in progress.
	jid             string // bare-number (NonAD) JID: chat storage / webhook partition key
	adJID           string // full AD JID (number:NN@s.whatsapp.net): pins the exact companion session
	logoutPending   bool   // Guarded by DeviceManager.mu to serialize cleanup with client attachment.
	purges          int    // Deletes waiting or running, guarded by DeviceManager.mu.
	registryOnly    bool   // Stored JID is a routing hint until a WhatsApp session confirms it.
	createdAt       time.Time
	lastPairedJID   string // Pacing only. Logout clears the active identity but keeps this number's age.
	pairedAt        time.Time
	onLoggedOut     func(deviceID string) // Callback for remote logout cleanup

	// Snapshots share their original slot's lifetime, even if its alias is reused.
	// The slot's mu guards the reservations and both completion signals.
	sendOwner    *DeviceInstance
	pendingSends map[*DeviceInstance]int // admitted snapshots, including previous accounts
	sendDrain    chan struct{}           // slot is draining
	sendDone     chan struct{}           // a purge is waiting for this snapshot

	// Pending passkey pairing state, populated by PairPasskey* events during login.
	passkeyChallenge     *types.WebAuthnPublicKey
	passkeyCode          string
	passkeySkipHandoffUX bool
}

func NewDeviceInstance(deviceID string, client *whatsmeow.Client, chatStorageRepo domainChatStorage.IChatStorageRepository) *DeviceInstance {
	instance := &DeviceInstance{
		id:              deviceID,
		client:          client,
		chatStorageRepo: chatStorageRepo,
		state:           domainDevice.DeviceStateDisconnected,
		createdAt:       time.Now(),
	}
	instance.refreshIdentityLocked()
	return instance
}

// WatchSockets belongs to this slot generation. Subscribe before checking
// credentials so a concurrent key change also closes a pending upgrade.
func (d *DeviceInstance) WatchSockets() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.socketsDone == nil {
		d.socketsDone = make(chan struct{})
	}
	return d.socketsDone
}

func (d *DeviceInstance) InvalidateSockets() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.socketsDone != nil {
		close(d.socketsDone)
		d.socketsDone = nil
	}
}

func (d *DeviceInstance) loginGate() chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loginLock == nil {
		d.loginLock = make(chan struct{}, 1)
	}
	return d.loginLock
}

// TryLockLogin lets background senders skip a busy slot without holding up other accounts.
func (d *DeviceInstance) TryLockLogin() (func(), bool) {
	lock := d.loginGate()
	select {
	case lock <- struct{}{}:
		return func() { <-lock }, true
	default:
		return nil, false
	}
}

// LockLogin serializes pairing while an unpaired slot swaps its client. The
// lock lives with the slot, so deleted or unknown IDs leave no registry entries.
func (d *DeviceInstance) LockLogin(ctx context.Context) (func(), error) {
	lock := d.loginGate()

	select {
	case lock <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// A cancelled request can win the select when both cases are ready.
	if err := ctx.Err(); err != nil {
		<-lock
		return nil, err
	}
	return func() { <-lock }, nil
}

func (d *DeviceInstance) ID() string {
	return d.id
}

func (d *DeviceInstance) GetClient() *whatsmeow.Client {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.client
}

// PairedSender captures one confirmed account, client and storage partition.
// A registry hint alone cannot authorize a send.
func (d *DeviceInstance) PairedSender() *DeviceInstance {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.client == nil || d.registryOnly || d.jid == "" {
		return nil
	}
	if d.sendOwner != nil {
		return d
	}
	return d.eventSnapshotLocked()
}

// GenerateMessageID uses whatsmeow's web ID generator with the captured account.
// The live client's Store.ID can be cleared concurrently by a remote logout.
func (d *DeviceInstance) GenerateMessageID() types.MessageID {
	jid := d.accountJID()
	return (&whatsmeow.Client{Store: &store.Device{ID: &jid}}).GenerateMessageID()
}

func (d *DeviceInstance) accountJID() types.JID {
	jid, _ := types.ParseJID(d.JID())
	return jid
}

func (d *DeviceInstance) GetChatStorage() domainChatStorage.IChatStorageRepository {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.chatStorageRepo
}

func (d *DeviceInstance) SetState(state domainDevice.DeviceState) {
	d.mu.Lock()
	d.state = state
	d.mu.Unlock()
}

func (d *DeviceInstance) State() domainDevice.DeviceState {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.state
}

func (d *DeviceInstance) DisplayName() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.displayName
}

func (d *DeviceInstance) PhoneNumber() string {
	_, phone, _ := d.Identity()
	return phone
}

// Identity reads the account fields together so a concurrent logout or re-pair
// cannot mix the phone number of one session with the JID of another.
func (d *DeviceInstance) Identity() (jid, phone, displayName string) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.registryOnly {
		return "", "", d.displayName
	}
	jid, displayName = d.jid, d.displayName

	// Restored slots can have a JID before a client is attached.
	if pn, err := utils.ParsePhoneJID(jid); err == nil {
		phone = pn.User
	}
	return jid, phone, displayName
}

// ConnectionStatus captures the login flag and account identity under the same
// lock. IsConnected may wait for a dial, so query the captured client outside it.
func (d *DeviceInstance) ConnectionStatus() domainApp.StatusResponse {
	d.mu.RLock()
	status := domainApp.StatusResponse{DeviceID: d.id}
	if d.registryOnly || d.jid == "" {
		d.mu.RUnlock()
		return status
	}
	client := d.client
	status.JID = d.jid
	status.IsLoggedIn = client.IsLoggedIn()
	status.IsBusiness = status.IsLoggedIn && d.isBusiness
	d.mu.RUnlock()
	status.IsConnected = client.IsConnected()
	return status
}

func (d *DeviceInstance) JID() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.jid
}

// ADJID returns the full companion identity (number:NN@s.whatsapp.net), or "" while
// the slot is unpaired / the suffix is not yet known.
func (d *DeviceInstance) ADJID() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.adJID
}

// LID returns the account address captured with this session. A remote
// logout may clear the live client's Store.LID during vote preparation.
func (d *DeviceInstance) LID() types.JID {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.lid
}

// PollSecretStore belongs to the paired sender even if remote logout
// replaces the live client's stores while a keyed poll is being prepared.
func (d *DeviceInstance) PollSecretStore() (store.MsgSecretStore, types.JID) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	id, _ := types.ParseJID(d.adJID)
	return d.msgSecrets, id
}

func (d *DeviceInstance) CreatedAt() time.Time {
	return d.createdAt
}

func (d *DeviceInstance) deviceRecord() *domainChatStorage.DeviceRecord {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return &domainChatStorage.DeviceRecord{
		DeviceID: d.id, DisplayName: d.displayName, JID: d.jid, ADJID: d.adJID,
		CreatedAt: d.createdAt, LastPairedJID: d.lastPairedJID, PairedAt: d.pairedAt,
	}
}

// SetClient attaches a WhatsApp client to this instance and updates metadata.
func (d *DeviceInstance) SetClient(client *whatsmeow.Client) {
	d.setClient(client, nil)
}

func (d *DeviceInstance) setClient(client *whatsmeow.Client, calls *VoiceCalls) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client != client {
		d.calls.close()
		d.calls = calls
	}
	if client == nil || d.client != client {
		// The previous account is only a cleanup hint until the new client pairs.
		d.registryOnly = true
		d.isBusiness = false
		d.contacts = nil
		d.msgSecrets = nil
		d.lid = types.EmptyJID
		d.client = client
		d.refreshIdentityLocked()
	}
	d.state = domainDevice.DeviceStateDisconnected
}

// ResetClient detaches the WhatsApp client and clears the session-derived identity
// (jid, phone number) so the slot can be re-paired with a fresh client on the next
// login. The device id, display name and creation time are preserved, keeping the
// slot in place after a logout.
func (d *DeviceInstance) ResetClient() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls.close()
	d.calls = nil
	d.client = nil
	d.contacts = nil
	d.msgSecrets = nil
	d.lid = types.EmptyJID
	d.registryOnly = false
	d.isBusiness = false
	d.jid = ""
	d.adJID = ""
	d.refreshChatStorageLocked()
	d.state = domainDevice.DeviceStateDisconnected
}

// SetChatStorage swaps the chat storage repository for this device.
func (d *DeviceInstance) SetChatStorage(repo domainChatStorage.IChatStorageRepository) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.chatStorageRepo = repo
	d.refreshChatStorageLocked()
}

// Swap the wrapper so in-flight operations keep the partition they started with.
func (d *DeviceInstance) refreshChatStorageLocked() {
	if scoped, ok := d.chatStorageRepo.(*deviceChatStorage); ok {
		previous := scoped.device
		if previous.client != d.client || previous.id != d.id || previous.registryOnly != d.registryOnly ||
			previous.jid != d.jid || previous.adJID != d.adJID || previous.lid != d.lid || previous.displayName != d.displayName {
			d.chatStorageRepo = bindChatStorage(d.eventSnapshotLocked(), scoped.IChatStorageRepository)
		}
	}
}

// IsConnected returns the live connection flag if a client exists.
func (d *DeviceInstance) IsConnected() bool {
	d.mu.RLock()
	client := d.client
	d.mu.RUnlock()
	if client == nil {
		return false
	}
	return client.IsConnected()
}

// IsLoggedIn returns the login status if a client exists.
func (d *DeviceInstance) IsLoggedIn() bool {
	d.mu.RLock()
	client := d.client
	d.mu.RUnlock()
	if client == nil {
		return false
	}
	return client.IsLoggedIn()
}

// UpdateStateFromClient refreshes the snapshot state based on the client flags.
func (d *DeviceInstance) UpdateStateFromClient() domainDevice.DeviceState {
	// IsConnected waits for a pending socket dial. Keep the slot available
	// to other operations, and discard this result if pairing changed.
	client := d.GetClient()
	state := domainDevice.DeviceStateDisconnected
	switch {
	case client != nil && client.IsLoggedIn():
		state = domainDevice.DeviceStateLoggedIn
	case client != nil && client.IsConnected():
		state = domainDevice.DeviceStateConnected
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client == client {
		d.state = state
	}
	return d.state
}

// Pairing supplies a free-form platform name. Only recognize the exact SMB
// platform identifiers from the protocol or an explicit business name.
func businessAccount(platform, businessName string) bool {
	switch strings.ToUpper(strings.TrimSpace(platform)) {
	case waSyncAction.PatchDebugData_SMBA.String(), waSyncAction.PatchDebugData_SMBI.String(),
		waWa6.ClientPayload_UserAgent_SMB_ANDROID.String(), waWa6.ClientPayload_UserAgent_SMB_IOS.String():
		return true
	}
	return strings.TrimSpace(businessName) != ""
}

// Both startup reconciliation and confirmed pairings use the bare number.
// A different companion of the same account keeps its pairing age.
func (d *DeviceInstance) adoptJIDLocked(jid types.JID) {
	d.registryOnly = false
	d.jid = jid.ToNonAD().String()
	d.adJID = jid.String()
	if d.jid != d.lastPairedJID {
		d.lastPairedJID = d.jid
		d.pairedAt = time.Now().UTC()
	}
}

// Adopt a restored client or a confirmed pairing. During pairing whatsmeow
// sets ID before Save initializes Contacts and can still roll back afterwards.
// Polls and unrelated events must never infer a session from that provisional ID.
func (d *DeviceInstance) refreshIdentityLocked() {
	if d.client != nil && d.client.Store != nil {
		// Pairing initializes the address book once per client. Device.Delete
		// clears ID and replaces Contacts concurrently with LoggedOut handlers.
		if d.registryOnly || d.jid == "" {
			if jid := d.client.Store.GetJID(); !jid.IsEmpty() {
				d.adoptJIDLocked(jid)
				d.lid = d.client.Store.GetLID()
				d.isBusiness = businessAccount(d.client.Store.Platform, d.client.Store.BusinessName)
				d.contacts = d.client.Store.Contacts
				d.msgSecrets = d.client.Store.MsgSecrets
			}
		}
		if !d.registryOnly && d.jid != "" {
			d.displayName = d.client.Store.PushName
		}
	}
	d.refreshChatStorageLocked()
}

// The owner can change after event admission. Snapshot the emitting client,
// account and repository together before a handler starts any I/O.
func (d *DeviceInstance) eventDevice(client *whatsmeow.Client) *DeviceInstance {
	return d.snapshotForEvent(client, nil)
}

func (d *DeviceInstance) snapshotForEvent(client *whatsmeow.Client, evt any) *DeviceInstance {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client != client {
		return nil
	}
	switch evt.(type) {
	case *events.Connected:
		// Login may supply the first LID for a restored phone-only store.
		if client != nil && client.Store != nil && !d.registryOnly && d.jid != "" {
			d.lid = client.Store.GetLID()
		}
		d.refreshIdentityLocked()
	case *events.PairSuccess:
		d.refreshIdentityLocked()
	case *events.PushNameSetting, *events.AppStateSyncComplete:
		if !d.registryOnly && d.jid != "" {
			d.refreshIdentityLocked()
		}
	}
	if scoped, ok := d.chatStorageRepo.(*deviceChatStorage); ok {
		return scoped.device
	}
	return d.eventSnapshotLocked()
}

func (d *DeviceInstance) eventSnapshotLocked() *DeviceInstance {
	return &DeviceInstance{
		id: d.id, jid: d.jid, adJID: d.adJID, registryOnly: d.registryOnly, displayName: d.displayName, isBusiness: d.isBusiness,
		client: d.client, contacts: d.contacts, msgSecrets: d.msgSecrets, lid: d.lid,
		chatStorageRepo: d.chatStorageRepo, sendOwner: cmp.Or(d.sendOwner, d), createdAt: d.createdAt,
		lastPairedJID: d.lastPairedJID, pairedAt: d.pairedAt,
	}
}

// BeginSend reserves a paired sender through its last write and webhook.
// A claim already admitted before a drain may still hand off to its writer.
func (d *DeviceInstance) BeginSend() (func(), bool) {
	return d.beginSend(true)
}

// BeginScheduleChange reserves this slot against purge without waiting for
// login or inbox provisioning. Schedule controls also work before pairing.
// It fails only while a logout or purge drains the slot's sends.
func (d *DeviceInstance) BeginScheduleChange() (release func(), ok bool) {
	slot := cmp.Or(d.sendOwner, d)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	// Pairing must not replace the client between the snapshot and reservation.
	return slot.eventSnapshotLocked().reserveSendLocked(false)
}

func (d *DeviceInstance) beginSend(allowHandoff bool) (func(), bool) {
	if d == nil || d.sendOwner == nil {
		return nil, false
	}
	d.sendOwner.mu.Lock()
	defer d.sendOwner.mu.Unlock()
	return d.reserveSendLocked(allowHandoff)
}

// Caller holds the slot's mu, which guards the reservations of its snapshots.
func (d *DeviceInstance) reserveSendLocked(allowHandoff bool) (func(), bool) {
	slot := d.sendOwner
	if slot.client != d.client || slot.jid != d.jid || (slot.sendDrain != nil && (!allowHandoff || slot.pendingSends[d] == 0)) {
		return nil, false
	}
	if slot.pendingSends == nil {
		slot.pendingSends = make(map[*DeviceInstance]int)
	}
	slot.pendingSends[d]++
	return func() {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		slot.pendingSends[d]--
		if slot.pendingSends[d] != 0 {
			return
		}
		delete(slot.pendingSends, d)
		if d.sendDone != nil {
			close(d.sendDone)
			d.sendDone = nil
		}
		if len(slot.pendingSends) == 0 && slot.sendDrain != nil {
			close(slot.sendDrain)
		}
	}, true
}

// A remote logout can clear or replace the slot's JID while an acknowledged
// send still owns a write to its original account.
func (d *DeviceInstance) pendingPartitionSend(partitions []string) <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	for sender := range d.pendingSends {
		if slices.Contains(partitions, sender.jid) {
			if sender.sendDone == nil {
				sender.sendDone = make(chan struct{})
			}
			return sender.sendDone
		}
	}
	return nil
}

// drainSends runs under the slot's login gate. No manager or device mutex is
// held while waiting for admitted work. A timed-out delete leaves the slot usable.
func (d *DeviceInstance) drainSends(ctx context.Context) (func(), error) {
	d.mu.Lock()
	done := make(chan struct{})
	d.sendDrain = done
	busy := len(d.pendingSends) != 0
	d.mu.Unlock()
	resume := func() {
		d.mu.Lock()
		d.sendDrain = nil
		d.mu.Unlock()
	}
	if busy {
		select {
		case <-done:
		case <-ctx.Done():
			resume()
			return nil, ctx.Err()
		}
	}
	return resume, nil
}

// SetPasskeyChallenge stores a pending WebAuthn challenge and clears any previous confirmation code.
func (d *DeviceInstance) SetPasskeyChallenge(pk *types.WebAuthnPublicKey) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.passkeyChallenge = pk
	d.passkeyCode = ""
	d.passkeySkipHandoffUX = false
}

// SetPasskeyConfirmation stores the pairing confirmation code and clears the pending challenge.
func (d *DeviceInstance) SetPasskeyConfirmation(code string, skipHandoffUX bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.passkeyChallenge = nil
	d.passkeyCode = code
	d.passkeySkipHandoffUX = skipHandoffUX
}

// PasskeyState returns the pending challenge, confirmation code and skip-handoff flag.
func (d *DeviceInstance) PasskeyState() (*types.WebAuthnPublicKey, string, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.passkeyChallenge, d.passkeyCode, d.passkeySkipHandoffUX
}

// ClearPasskeyState resets all pending passkey pairing state.
func (d *DeviceInstance) ClearPasskeyState() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.passkeyChallenge = nil
	d.passkeyCode = ""
	d.passkeySkipHandoffUX = false
}

func (d *DeviceInstance) SetOnLoggedOut(callback func(deviceID string)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onLoggedOut = callback
}

func (d *DeviceInstance) TriggerLoggedOut() {
	d.triggerLoggedOut(d.GetClient())
}

// A webhook lookup can outlive the emitting client. Read the callback and
// check its owner together so a late event never runs its replacement's reset.
func (d *DeviceInstance) triggerLoggedOut(client *whatsmeow.Client) bool {
	d.mu.RLock()
	if d.client != client {
		d.mu.RUnlock()
		return false
	}
	callback := d.onLoggedOut
	deviceID := d.id
	d.mu.RUnlock()

	if callback != nil {
		callback(deviceID)
	}
	return true
}
