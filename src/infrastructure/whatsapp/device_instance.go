package whatsapp

import (
	"context"
	"sync"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// DeviceInstance bundles a WhatsApp client with device metadata and scoped storage.
type DeviceInstance struct {
	ensureMu        sync.Mutex // serialize lazy client creation without blocking other slots
	loginLock       chan struct{}
	mu              sync.RWMutex
	id              string
	client          *whatsmeow.Client
	calls           *VoiceCalls // belongs to this exact client, including across startup adoption
	chatStorageRepo domainChatStorage.IChatStorageRepository
	state           domainDevice.DeviceState
	displayName     string
	jid             string // bare-number (NonAD) JID: chat storage / webhook partition key
	adJID           string // full AD JID (number:NN@s.whatsapp.net): pins the exact companion session
	logoutPending   bool   // Guarded by DeviceManager.mu to serialize cleanup with client attachment.
	registryOnly    bool   // Stored JID is a routing hint until a WhatsApp session confirms it.
	createdAt       time.Time
	onLoggedOut     func(deviceID string) // Callback for remote logout cleanup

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

func (d *DeviceInstance) CreatedAt() time.Time {
	return d.createdAt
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
	d.client = client
	if client == nil {
		// Keep the routing JID for a cleanup retry without advertising the old account.
		d.registryOnly = true
	}
	d.refreshIdentityLocked()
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
	d.registryOnly = false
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
		if previous.client != d.client || previous.id != d.id || previous.jid != d.jid || previous.adJID != d.adJID {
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
	d.mu.Lock()
	defer d.mu.Unlock()

	switch {
	case d.client != nil && d.client.IsLoggedIn():
		d.state = domainDevice.DeviceStateLoggedIn
	case d.client != nil && d.client.IsConnected():
		d.state = domainDevice.DeviceStateConnected
	default:
		d.state = domainDevice.DeviceStateDisconnected
	}

	d.refreshIdentityLocked()
	return d.state
}

func (d *DeviceInstance) refreshIdentityLocked() {
	if d.client != nil && d.client.Store != nil && d.client.Store.ID != nil {
		d.registryOnly = false
		d.jid = d.client.Store.ID.ToNonAD().String()
		d.adJID = d.client.Store.ID.String()
		d.displayName = d.client.Store.PushName
	}
	d.refreshChatStorageLocked()
}

// The owner can change after event admission. Snapshot the emitting client,
// account and repository together before a handler starts any I/O.
func (d *DeviceInstance) eventDevice(client *whatsmeow.Client) *DeviceInstance {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client != client {
		return nil
	}
	d.refreshIdentityLocked()
	if scoped, ok := d.chatStorageRepo.(*deviceChatStorage); ok {
		return scoped.device
	}
	return d.eventSnapshotLocked()
}

func (d *DeviceInstance) eventSnapshotLocked() *DeviceInstance {
	return &DeviceInstance{
		id: d.id, jid: d.jid, adJID: d.adJID, registryOnly: d.registryOnly,
		client: d.client, chatStorageRepo: d.chatStorageRepo,
	}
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
	d.mu.RLock()
	callback := d.onLoggedOut
	deviceID := d.id
	d.mu.RUnlock()

	if callback != nil {
		callback(deviceID)
	}
}
