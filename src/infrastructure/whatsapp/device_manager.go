package whatsapp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	fiberUtils "github.com/gofiber/utils/v2"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// DeviceManager keeps a registry of active device instances.
type DeviceManager struct {
	mu        sync.RWMutex
	purgeMu   sync.Mutex
	devices   map[string]*DeviceInstance
	transient *DeviceInstance
	store     *sqlstore.Container
	keys      *sqlstore.Container
	storage   domainChatStorage.IChatStorageRepository
}

func NewDeviceManager(store *sqlstore.Container, keys *sqlstore.Container, chatStorageRepo domainChatStorage.IChatStorageRepository) *DeviceManager {
	return &DeviceManager{
		devices: make(map[string]*DeviceInstance),
		store:   store,
		keys:    keys,
		storage: chatStorageRepo,
	}
}

func (m *DeviceManager) AddDevice(instance *DeviceInstance) error {
	if instance == nil || instance.ID() == "" {
		return pkgError.ErrDeviceNotFound
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.persistInstanceRecord(instance); err != nil {
		return err
	}
	m.attachClientLocked(instance, instance.GetClient())
	m.devices[instance.ID()] = instance
	return nil
}

func (m *DeviceManager) GetDevice(id string) (*DeviceInstance, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	instance, ok := m.devices[id]
	return instance, ok
}

// GetDeviceForRequest rejects a replacement slot if the original was purged
// after authorization. Startup callers have no request selection.
func (m *DeviceManager) GetDeviceForRequest(ctx context.Context, id string) (*DeviceInstance, bool) {
	inst, ok := m.GetDevice(id)
	if selected, bound := DeviceFromContext(ctx); bound && selected != inst {
		return nil, false
	}
	return inst, ok
}

func (m *DeviceManager) getDeviceByJID(jid string) (*DeviceInstance, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	// A bare-number alias is only usable while one slot owns the number.
	var match *DeviceInstance
	for _, inst := range m.devices {
		if inst == nil || (inst.ADJID() != jid && inst.JID() != jid) {
			continue
		}
		if match != nil {
			return nil, false
		}
		match = inst
	}
	return match, match != nil
}

// storeIdentity returns the most precise store identity a slot knows: the full AD JID
// once the companion suffix is known, otherwise the bare-number JID.
func storeIdentity(inst *DeviceInstance) string {
	if inst == nil {
		return ""
	}
	if ad := inst.ADJID(); ad != "" {
		return ad
	}
	return inst.JID()
}

// A legacy slot may know only the account JID. Even a single remaining
// session in the database can belong to another slot on that account.
func (m *DeviceManager) cleanupIdentity(ctx context.Context, inst *DeviceInstance) (string, bool, error) {
	jid := storeIdentity(inst)
	target, _ := types.ParseJID(jid)
	bare := jid != "" && target.Device == 0
	requireLink := false
	if m.storage != nil && (bare || strings.Contains(inst.ID(), "@")) {
		var err error
		// Logout also cleans an idle slot for a caller that has already gone.
		requireLink, err = m.storage.HasDeviceAPIKeys(context.WithoutCancel(ctx))
		if err != nil {
			return "", false, fmt.Errorf("check device API keys before cleanup: %w", err)
		}
	}
	if bare {
		if requireLink {
			// A registered Device-0 companion also prints as a bare JID.
			// An empty ADJID is only a hint and never authorizes cleanup.
			return inst.ADJID(), true, nil
		}
		if owner, _ := m.getDeviceByJID(jid); owner != inst {
			return "", false, nil
		}
	}
	return jid, requireLink, nil
}

// registeredAccount trusts the companion recorded for a slot whose session row
// is gone, unless another stored session of that number could own the history.
func (m *DeviceManager) registeredAccount(ctx context.Context, inst *DeviceInstance) (string, error) {
	companion, err := types.ParseJID(inst.ADJID())
	if err != nil || companion.User == "" || m.store == nil {
		return "", nil
	}
	sessions, err := m.store.GetAllDevices(ctx)
	if err != nil {
		return "", fmt.Errorf("check sessions before cleanup: %w", err)
	}
	account := companion.ToNonAD()
	for _, session := range sessions {
		if session.ID != nil && session.ID.ToNonAD() == account && *session.ID != companion {
			return "", nil
		}
	}
	return account.String(), nil
}

// slotIdentityMatches reports whether an existing slot refers to the same companion
// session as the given identity. When both sides know their AD JID it must match
// exactly (two slots may share a number); otherwise the bare number decides (records
// predating the ad_jid column).
func slotIdentityMatches(inst *DeviceInstance, nonAD, adJID string) bool {
	if inst == nil {
		return false
	}
	instAD := inst.ADJID()
	if adJID != "" && instAD != "" {
		return instAD == adJID
	}
	return nonAD != "" && inst.JID() == nonAD
}

// IsHealthy returns true if the device manager is initialized and has a valid store connection.
// Note: This is a service initialization check, not a live connectivity check.
// Returning true indicates the internal store is ready, but does not guarantee
// that any WhatsApp device connections are currently active or authenticated.
func (m *DeviceManager) IsHealthy() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.store != nil
}

// DefaultDevice returns the only registered device when running in single-device mode.
func (m *DeviceManager) DefaultDevice() *DeviceInstance {
	if m == nil {
		return nil
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(m.devices) != 1 {
		return nil
	}

	for _, inst := range m.devices {
		return inst
	}

	return nil
}

// ResolveDevice matches the exact registered ID or a unique JID. CreateDevice
// stores IDs verbatim, so only an omitted ID may select the default device.
func (m *DeviceManager) ResolveDevice(deviceID string) (*DeviceInstance, string, error) {
	if m == nil {
		return nil, "", fmt.Errorf("device manager not initialized")
	}

	if deviceID != "" {
		if inst, ok := m.GetDevice(deviceID); ok && inst != nil {
			return inst, deviceID, nil
		}
		if inst, ok := m.getDeviceByJID(deviceID); ok && inst != nil {
			return inst, inst.ID(), nil
		}
		return nil, deviceID, fmt.Errorf("device %s not found", deviceID)
	}

	if inst := m.DefaultDevice(); inst != nil {
		return inst, inst.ID(), nil
	}

	return nil, "", fmt.Errorf("device id is required")
}

// Purge must never fall back to the only device when the ID is missing.
func (m *DeviceManager) resolveDeviceForPurge(deviceID string) (*DeviceInstance, string, error) {
	if m == nil {
		return nil, "", fmt.Errorf("device manager not initialized")
	}
	if deviceID == "" {
		return nil, "", fmt.Errorf("device id is required")
	}
	inst, resolvedID, err := m.ResolveDevice(deviceID)
	if err != nil {
		return nil, deviceID, pkgError.ErrDeviceNotFound
	}
	return inst, resolvedID, nil
}

// RemoveDevice detaches a slot from memory. Use PurgeDevice for a durable delete.
func (m *DeviceManager) RemoveDevice(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst := m.devices[id]; inst != nil {
		inst.InvalidateSockets()
		inst.VoiceCalls(inst.GetClient()).close()
	}
	delete(m.devices, id)
	newsletterLiveUpdates.stopDevice(id)
}

// deleteStoreRowsForJID removes the whatsmeow device rows (primary + keys containers)
// matching the given identity. A full AD JID (number:NN@s.whatsapp.net) deletes exactly
// that companion session; a bare-number JID (legacy slots that never stored the AD
// form) deletes only when it matches a single row — several sibling companion rows for
// one number are ambiguous, and deleting here could kill another slot's live session
// (issue #760). Exact mode also matches Device 0 by its precise JID.
// An empty JID or an already removed row is a no-op.
func (m *DeviceManager) deleteStoreRowsForJID(ctx context.Context, jid string, exact bool) error {
	if strings.TrimSpace(jid) == "" {
		return nil
	}
	target, err := types.ParseJID(jid)
	if err != nil || target.User == "" {
		return nil
	}

	var firstErr error
	deleteFrom := func(container *sqlstore.Container, label string) {
		if container == nil {
			return
		}
		devices, err := container.GetAllDevices(ctx)
		if err != nil {
			logrus.WithError(err).Warnf("[DEVICE_MANAGER] failed to enumerate %s devices for jid %s", label, jid)
			firstErr = errors.Join(firstErr, err)
			return
		}
		var matches []*store.Device
		for _, dev := range devices {
			if dev == nil || dev.ID == nil {
				continue
			}
			if dev.ID.ToNonAD() != target.ToNonAD() {
				continue
			}
			// An AD target deletes only its exact companion row. A bare-number
			// row of the same number may be a legacy slot's usable session.
			if (exact || target.Device != 0) && *dev.ID != target {
				continue
			}
			matches = append(matches, dev)
		}
		if target.Device == 0 && len(matches) > 1 {
			logrus.Warnf("[DEVICE_MANAGER] %d companion sessions in %s store match %s; skipping delete to avoid removing a sibling slot's session", len(matches), label, jid)
			return
		}
		for _, dev := range matches {
			if err := container.DeleteDevice(ctx, dev); err != nil {
				logrus.WithError(err).Warnf("[DEVICE_MANAGER] failed to delete jid %s from %s store", jid, label)
				firstErr = errors.Join(firstErr, err)
			}
		}
	}

	deleteFrom(m.store, "primary")
	if m.keys != nil && m.keys != m.store {
		deleteFrom(m.keys, "keys")
	}
	return firstErr
}

// PurgeDevice cleanly logs out a device, removes its persisted records (store/keys),
// deletes its chatstorage data, and removes it from the in-memory registry.
func (m *DeviceManager) PurgeDevice(ctx context.Context, deviceID string) error {
	inst, resolvedID, err := m.resolveDeviceForPurge(deviceID)
	if err != nil {
		return err
	}
	// Mark the delete before waiting, so a remote logout from here on keeps
	// the account that identifies the history to remove.
	m.mu.Lock()
	inst.purges++
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		inst.purges--
		m.mu.Unlock()
	}()

	unlock, err := inst.LockLogin(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	resume, err := inst.drainSends(ctx)
	if err != nil {
		return err
	}
	defer resume()
	inst.ensureMu.Lock()
	defer inst.ensureMu.Unlock()
	if current, _ := m.GetDevice(resolvedID); current != inst {
		return pkgError.ErrDeviceNotFound
	}

	// Wait before unlinking so a timeout on an old companion's writer leaves
	// this client intact. Recheck after unlinking in case ownership changed.
	if _, err := m.lockPurgePartitions(ctx, inst); err != nil {
		return err
	}
	m.purgeMu.Unlock()

	// Resolve the device's WhatsApp identity before tearing anything down so we can
	// delete its whatsmeow store rows even when no live client is attached.
	jid, requireLink, err := m.cleanupIdentity(ctx, inst)
	if err != nil {
		return err
	}
	// The WhatsApp store is cleared before the chat transaction. Preserve
	// confirmed ownership first so a restart cannot turn it into a mere hint.
	account, _, _ := inst.Identity()
	if requireLink && account == "" {
		if account, err = m.registeredAccount(ctx, inst); err != nil {
			return err
		}
	}
	if requireLink && jid != "" && account != "" {
		// The registry may still lack a pairing whose write failed.
		registered, err := m.storage.UpdateDeviceSession(inst.deviceRecord())
		if err != nil {
			return fmt.Errorf("record device session: %w", err)
		}
		// A committed purge can lose its acknowledgement. Its retry finds the
		// row gone and keeps the account an earlier attempt already marked.
		if registered || inst.purgeAccount != account {
			if err := m.storage.MarkDevicePurge(ctx, resolvedID, inst.CreatedAt(), account); err != nil {
				return fmt.Errorf("record device purge: %w", err)
			}
			inst.purgeAccount = account
		}
	}
	if cli := inst.GetClient(); cli != nil {
		// Detach before unlinking. A local retry still needs the account identity,
		// but must not reuse the old client or process its late logout events.
		inst.SetOnLoggedOut(nil)
		inst.SetClient(nil)
		inst.ClearPasskeyState()
		// The WhatsApp unlink is best-effort: a dead/expired session may fail
		// here, but that must not block local cleanup or fail the purge.
		if err := cli.Logout(ctx); err != nil {
			logrus.WithError(err).Warnf("[DEVICE_MANAGER] remote unlink failed for device %s (best-effort)", resolvedID)
		}
		cli.Disconnect()
	}

	// WhatsApp sessions live outside the chat database. Clean them first so
	// any failure leaves the complete local registry and history for retry.
	if err := m.deleteStoreRowsForJID(ctx, jid, requireLink); err != nil {
		return err
	}
	// Two concurrent purges of sibling slots must let the last one remove
	// the account partition. Don't block unrelated device lookups on SQL.
	partitions, err := m.lockPurgePartitions(ctx, inst)
	if err != nil {
		return err
	}
	defer m.purgeMu.Unlock()
	if m.storage != nil {
		// A bare registry hint or a JID-shaped alias may name a quarantined
		// account's history. Only the exact companion owns its partition.
		if requireLink {
			partitions = slices.DeleteFunc(partitions, func(partition string) bool {
				return strings.Contains(partition, "@") && (jid == "" || partition != inst.purgeAccount)
			})
		}
		if err := m.storage.PurgeDeviceData(resolvedID, partitions...); err != nil {
			return err
		}
	}
	m.RemoveDevice(resolvedID)
	if reg := chatwoot.GetClientRegistry(); reg != nil {
		reg.Invalidate(resolvedID)
	}
	return nil
}

// On success the caller owns purgeMu. Release it while waiting so unrelated
// purges can finish, then recompute which partitions are still ours to delete.
func (m *DeviceManager) lockPurgePartitions(ctx context.Context, inst *DeviceInstance) ([]string, error) {
	for {
		m.purgeMu.Lock()
		if m.storage == nil {
			return nil, nil
		}
		keys, pending := m.purgePartitions(inst)
		if pending == nil {
			return keys, nil
		}
		m.purgeMu.Unlock()
		select {
		case <-pending:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Include both pre-pairing and account data, unless another live slot uses
// the partition. The repository also checks persisted slots in its transaction.
func (m *DeviceManager) purgePartitions(inst *DeviceInstance) ([]string, <-chan struct{}) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	keys := []string{inst.ID()}
	if jid := strings.TrimSpace(inst.JID()); jid != "" && jid != inst.ID() {
		keys = append(keys, jid)
	}
	keys = slices.DeleteFunc(keys, func(key string) bool {
		for id, other := range m.devices {
			if other != nil && other != inst && (id == key || strings.TrimSpace(other.JID()) == key) {
				return true
			}
		}
		return false
	})
	for _, other := range m.devices {
		if other != nil && other != inst {
			if pending := other.pendingPartitionSend(keys); pending != nil {
				return nil, pending
			}
		}
	}
	return keys, nil
}

// LogoutDeviceKeepSlot logs the device out of WhatsApp (clearing its session/keys)
// but PRESERVES the device slot in the registry, so it keeps its id and display name
// and can be re-paired later under the same id. Unlike PurgeDevice, it does not remove
// the device record.
func (m *DeviceManager) LogoutDeviceKeepSlot(ctx context.Context, deviceID string) error {
	if deviceID == "" {
		return fmt.Errorf("device id is required")
	}

	inst, ok := m.GetDeviceForRequest(ctx, deviceID)
	if !ok || inst == nil {
		return pkgError.ErrDeviceNotFound
	}

	// Preserve cleanup of an idle slot even when its caller has already
	// cancelled. Only wait for a busy slot while the request is active.
	unlock, acquired := inst.TryLockLogin()
	if !acquired {
		var err error
		unlock, err = inst.LockLogin(ctx)
		if err != nil {
			return err
		}
	}
	defer unlock()
	resume, err := inst.drainSends(ctx)
	if err != nil {
		return err
	}
	defer resume()
	inst.ensureMu.Lock()
	defer inst.ensureMu.Unlock()
	if current, _ := m.GetDevice(deviceID); current != inst {
		return pkgError.ErrDeviceNotFound
	}

	return m.clearDeviceSession(ctx, inst, inst.GetClient(), true)
}

// keepSlotLogout resolves an ID for local cleanup. Remote logout callbacks
// already know the slot and must not resolve their alias again.
func (m *DeviceManager) keepSlotLogout(ctx context.Context, deviceID string) error {
	inst, ok := m.GetDevice(deviceID)
	if !ok || inst == nil {
		// Startup may have moved the client from its original AD JID to a named slot.
		// Prefer an exact companion match, then an unambiguous legacy number.
		if parsed, err := types.ParseJID(deviceID); err == nil && parsed.User != "" {
			inst, ok = m.getDeviceByJID(parsed.String())
			if !ok {
				inst, ok = m.getDeviceByJID(parsed.ToNonAD().String())
			}
		}
		if !ok || inst == nil {
			return pkgError.ErrDeviceNotFound
		}
	}
	return m.clearDeviceSession(ctx, inst, inst.GetClient(), false)
}

func (m *DeviceManager) clearDeviceSession(ctx context.Context, inst *DeviceInstance, client *whatsmeow.Client, unlink bool) error {
	// Logout can disconnect the client and delete its store. Resolve cleanup
	// policy first so a failed lookup leaves an active session untouched.
	jid, requireLink, err := m.cleanupIdentity(ctx, inst)
	if err != nil {
		if !unlink {
			// The phone already ended this session, so its client is useless.
			m.deferSessionCleanup(inst, client)
		}
		return err
	}
	if unlink && client != nil {
		inst.VoiceCalls(client).close()
		// Attempt the unlink even for a temporarily disconnected pairing.
		// A failed remote request must not prevent local cleanup.
		if inst.PairedSender() != nil {
			if err := client.Logout(ctx); err != nil {
				logrus.WithError(err).Warnf("[DEVICE_MANAGER] remote unlink failed for device %s (best-effort)", inst.ID())
			}
		}
		client.Disconnect()
	}
	newsletterLiveUpdates.stopDevice(inst.ID())

	if err := m.deleteStoreRowsForJID(ctx, jid, requireLink); err != nil {
		m.deferSessionCleanup(inst, client)
		return err
	}
	if unlink {
		// A remote logout can reset the slot while the unlink is in flight.
		// The caller's login gate and ensureMu admit no new client meanwhile.
		client = inst.GetClient()
	}
	return m.resetDeviceKeepSlot(inst, client, !unlink)
}

// deferSessionCleanup keeps the exact companion JID for a retried logout, but
// never reconnects the surviving row.
func (m *DeviceManager) deferSessionCleanup(inst *DeviceInstance, client *whatsmeow.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst.GetClient() == client {
		inst.logoutPending = true
		inst.SetClient(nil)
	}
}

// resetDeviceKeepSlot detaches the in-memory client and clears the persisted session
// identity (jid) while keeping the device slot (id + display name) in both the
// in-memory registry and the persisted device registry. EnsureClient rebuilds a
// fresh client on the next login, so the slot can be re-paired under the same id.
func (m *DeviceManager) resetDeviceKeepSlot(inst *DeviceInstance, client *whatsmeow.Client, remote bool) error {
	deviceID := inst.ID()
	m.mu.Lock()
	if m.devices[deviceID] != inst || inst.GetClient() != client {
		m.mu.Unlock()
		return pkgError.ErrDeviceNotFound
	}
	if remote && inst.purges > 0 {
		// If the delete fails, the slot waits for its retry or a logout.
		inst.logoutPending = true
		inst.SetClient(nil)
		m.mu.Unlock()
		return nil
	}
	inst.ResetClient()
	// A retained slot can be paired again as soon as the client goes away.
	// Keep EnsureClient from attaching a new session until this write settles.
	inst.logoutPending = true
	m.mu.Unlock()

	if m.storage != nil && strings.TrimSpace(deviceID) != "" {
		if _, err := m.storage.UpdateDeviceSession(inst.deviceRecord()); err != nil {
			return fmt.Errorf("persist logged-out device %s: %w", deviceID, err)
		}
	}
	m.mu.Lock()
	inst.logoutPending = false
	m.mu.Unlock()
	return nil
}

// CreateDevice registers a new device placeholder so routes can be scoped strictly by device_id.
func (m *DeviceManager) CreateDevice(ctx context.Context, request domainDevice.AddRequest) (*DeviceInstance, error) {
	if m == nil {
		return nil, fmt.Errorf("device manager not initialized")
	}

	id := request.DeviceID
	if id == "" {
		id = fiberUtils.UUID()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.devices[id]; exists {
		return nil, domainChatStorage.ErrDeviceAlreadyExists
	}

	instance := NewDeviceInstance(id, nil, newDeviceChatStorage(id, m.storage))
	if m.storage != nil {
		if err := m.storage.CreateDeviceRecord(ctx, id, instance.CreatedAt(), request.DeviceWebhookConfig, request.ProxyURL); err != nil {
			return nil, fmt.Errorf("persist device: %w", err)
		}
	} else if request.DeviceWebhookConfig != nil || request.ProxyURL != "" {
		return nil, fmt.Errorf("device storage unavailable")
	}
	m.devices[id] = instance
	logrus.WithContext(ctx).Infof("[DEVICE_MANAGER] created device placeholder %s", id)
	return instance, nil
}

func (m *DeviceManager) ListDevices() []*DeviceInstance {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make([]*DeviceInstance, 0, len(m.devices))
	for _, instance := range m.devices {
		result = append(result, instance)
	}

	// Sort by CreatedAt ascending (oldest first) for stable UI ordering.
	// Use ID as tie-breaker when CreatedAt is equal.
	slices.SortFunc(result, func(a, b *DeviceInstance) int {
		if cmp := a.CreatedAt().Compare(b.CreatedAt()); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID(), b.ID())
	})

	return result
}

// LoadExistingDevices registers existing device records in the store container without connecting them.
// This keeps the registry aware of all device IDs even before their clients are initialized.
func (m *DeviceManager) LoadExistingDevices(ctx context.Context) error {
	if m == nil || m.store == nil {
		return fmt.Errorf("device manager not initialized")
	}

	// A failed read must not look like an empty registry. Reconnecting a
	// session under its JID would bypass its slot's proxy and webhook policy.
	requireLink := false
	if m.storage != nil {
		records, err := m.storage.ListDeviceRecords()
		if err != nil {
			return fmt.Errorf("load device registry: %w", err)
		}
		logrus.Infof("[DEVICE_MANAGER] discovered %d device records in registry", len(records))
		requireLink = m.loadFromRegistry(records)
	}

	// Load from WhatsMeow store
	devices, err := m.store.GetAllDevices(ctx)
	if err != nil {
		return err
	}

	logrus.Infof("[DEVICE_MANAGER] discovered %d device records in store", len(devices))
	for _, dev := range devices {
		if dev == nil || dev.ID == nil {
			continue
		}
		adJID := dev.ID.String()
		nonAD := dev.ID.ToNonAD().String()

		m.mu.RLock()
		var exactMatch, legacyMatch, orphanSlot *DeviceInstance
		numberClaimed := false
		for _, inst := range m.devices {
			switch {
			case inst.ADJID() == adJID:
				exactMatch = inst
			case inst.JID() == nonAD:
				numberClaimed = true
				if inst.ADJID() == "" && legacyMatch == nil {
					legacyMatch = inst
				}
			case inst.JID() == "" && inst.ADJID() == "" && orphanSlot == nil:
				orphanSlot = inst
			}
		}
		m.mu.RUnlock()

		// Slot already mapped to this exact companion session.
		if exactMatch != nil {
			m.applyStoreJID(exactMatch, *dev.ID)
			// EnsureDefault can adopt an existing session before there is a
			// registry record. Persist the final slot only after reconciliation.
			if exactMatch.ID() == adJID {
				if err := m.persistInstanceRecord(exactMatch); err != nil {
					return fmt.Errorf("persist startup device: %w", err)
				}
			}
			continue
		}

		// whatsmeow saves the session before GOWA persists the slot binding.
		// An unclaimed row could belong to a protected slot. Leave it in the
		// store, without exposing it through a new or unprotected alias.
		if requireLink {
			logrus.Warn("[DEVICE_MANAGER] skipping a session without a registered companion ID while Device API keys are active")
			continue
		}

		// Legacy slot that only stored the bare number: backfill the companion identity
		// from the store row. When a number has several rows and no recorded AD JIDs the
		// first row wins — that ambiguity predates the ad_jid column.
		if legacyMatch != nil {
			logrus.Infof("[DEVICE_MANAGER] backfilling companion %s for device %s", adJID, legacyMatch.ID())
			m.applyStoreJID(legacyMatch, *dev.ID)
			m.persistInstanceRecord(legacyMatch)
			continue
		}

		// Another slot already claims this number with a different companion: leave the
		// row alone instead of adopting it — dialing it would churn against a dead or
		// sibling session (issue #760).
		if numberClaimed {
			logrus.Warnf("[DEVICE_MANAGER] leaving unreferenced companion session %s alone: number already claimed by another slot", adJID)
			continue
		}

		// Match orphaned device (registered slot without a session) with this row.
		if orphanSlot != nil {
			logrus.Infof("[DEVICE_MANAGER] matching orphaned device %s with JID %s", orphanSlot.ID(), nonAD)
			m.applyStoreJID(orphanSlot, *dev.ID)
			m.persistInstanceRecord(orphanSlot)
			continue
		}

		// Create new device instance
		instance := NewDeviceInstance(nonAD, nil, newDeviceChatStorage(nonAD, m.storage))
		instance.SetState(domainDevice.DeviceStateDisconnected)
		m.applyStoreJID(instance, *dev.ID)
		if err := m.AddDevice(instance); err != nil {
			return fmt.Errorf("persist discovered device: %w", err)
		}
	}

	return nil
}

// applyStoreJID stamps a store row's identity onto a slot: the bare number as the
// chat-storage partition key and the full AD JID as the companion identity.
func (m *DeviceManager) applyStoreJID(instance *DeviceInstance, storeJID types.JID) {
	if instance == nil || storeJID.IsEmpty() {
		return
	}
	instance.mu.Lock()
	instance.adoptJIDLocked(storeJID)
	instance.chatStorageRepo = newDeviceChatStorage(instance.jid, m.storage)
	instance.refreshChatStorageLocked()
	instance.mu.Unlock()
}

// persistInstanceRecord upserts the slot's registry record from its in-memory state.
func (m *DeviceManager) persistInstanceRecord(inst *DeviceInstance) error {
	if m.storage == nil || inst == nil || strings.TrimSpace(inst.ID()) == "" {
		return nil
	}
	return m.storage.SaveDeviceRecord(inst.deviceRecord())
}

// loadFromRegistry loads devices from the registry. Boot reconciliation never deletes
// registry records: two slots may legitimately share a phone number as distinct
// companion sessions (issue #760), and even a genuinely stale record is only skipped
// here — deletion belongs to explicit remove/purge.
func (m *DeviceManager) loadFromRegistry(records []*domainChatStorage.DeviceRecord) bool {
	// A named alias can contain '@'. Only an exact account or companion
	// identifier could have been generated from this session by startup.
	namedCompanions := make(map[string][]string)
	requireLink := false
	for _, rec := range records {
		if rec == nil || strings.TrimSpace(rec.DeviceID) == "" {
			continue
		}
		if rec.JID != "" && rec.DeviceID != rec.JID && rec.DeviceID != rec.ADJID {
			namedCompanions[rec.JID] = append(namedCompanions[rec.JID], rec.ADJID)
		}
		requireLink = requireLink || rec.HasAPIKey
	}

	// InitWaCLI preloads GetFirstDevice under its AD JID. Keep that
	// provisional client only for an exact registry match. Otherwise it
	// would look like an already registered, unprotected slot below.
	var startup map[string]*DeviceInstance
	if requireLink {
		m.mu.Lock()
		startup = m.devices
		m.devices = make(map[string]*DeviceInstance, len(records))
		m.mu.Unlock()
	}

	// The AD JID identifies the exact companion, so two slots on the same number are
	// distinct identities. Only records predating the ad_jid column fall back to the
	// bare number, where a duplicate is ambiguous and skipped (never deleted).
	seenIdentities := make(map[string]bool)
	for _, rec := range records {
		if rec == nil || strings.TrimSpace(rec.DeviceID) == "" {
			continue
		}

		// A different, known companion on this number still owns its own slot.
		owners := namedCompanions[rec.JID]
		if (rec.DeviceID == rec.JID || rec.DeviceID == rec.ADJID) && len(owners) != 0 &&
			(rec.ADJID == "" || slices.Contains(owners, "") || slices.Contains(owners, rec.ADJID)) {
			logrus.Warnf("[DEVICE_MANAGER] skipping auto-created device %s: a named slot claims this session", rec.DeviceID)
			continue
		}

		identity := rec.ADJID
		if identity == "" {
			identity = rec.JID
		}
		if identity != "" {
			if seenIdentities[identity] {
				logrus.Warnf("[DEVICE_MANAGER] skipping device %s: identity %s already loaded (record kept; remove the slot explicitly if stale)", rec.DeviceID, identity)
				continue
			}
			seenIdentities[identity] = true
		}

		instance := NewDeviceInstance(rec.DeviceID, nil, newDeviceChatStorage(rec.DeviceID, m.storage))
		if !rec.CreatedAt.IsZero() {
			instance.createdAt = rec.CreatedAt
		}
		instance.displayName = rec.DisplayName
		instance.registryOnly = true
		instance.jid = rec.JID
		instance.adJID = rec.ADJID
		if rec.PurgeAccount == rec.JID {
			instance.purgeAccount = rec.PurgeAccount
		}
		instance.lastPairedJID = cmp.Or(rec.LastPairedJID, rec.JID)
		if instance.lastPairedJID != "" {
			instance.pairedAt = cmp.Or(rec.PairedAt, instance.createdAt)
		}
		instance.refreshChatStorageLocked()

		// Publish the destination and retire the source under one registry lock.
		m.mu.Lock()
		existing := m.devices[rec.DeviceID]
		if requireLink {
			existing = startup[rec.ADJID]
			if existing != nil && existing.ADJID() != rec.ADJID {
				existing = nil
			}
		} else if existing == nil {
			for id, inst := range m.devices {
				if slotIdentityMatches(inst, rec.JID, rec.ADJID) {
					existing = inst
					delete(m.devices, id)
					break
				}
			}
		}
		if !requireLink && existing == nil && slotIdentityMatches(m.transient, rec.JID, rec.ADJID) {
			existing = m.transient
		}
		if existing != nil {
			m.moveClientLocked(instance, existing)
		} else {
			m.attachClientLocked(instance, nil)
		}
		m.devices[rec.DeviceID] = instance
		m.mu.Unlock()
		m.persistInstanceRecord(instance)
	}
	return requireLink
}

// EnsureDefault registers the startup client as the default device if present.
// It checks both by device ID and by JID to avoid creating duplicates.
func (m *DeviceManager) EnsureDefault(instance *DeviceInstance) {
	if instance == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if instance.ID() == "" {
		m.transient = instance
		m.attachClientLocked(instance, instance.GetClient())
		return
	}
	if current, ok := m.devices[instance.ID()]; ok {
		m.attachClientLocked(current, current.GetClient())
		return
	}
	if jid := instance.JID(); jid != "" {
		for _, current := range m.devices {
			if slotIdentityMatches(current, jid, instance.ADJID()) {
				m.moveClientLocked(current, instance)
				return
			}
		}
	}
	m.attachClientLocked(instance, instance.GetClient())
	m.devices[instance.ID()] = instance
}

var errLogoutPending = errors.New("device cleanup pending: retry logout before login")

// EnsureClient returns a device instance with an initialized WhatsApp client.
// It lazily creates the underlying store device and registers event handlers.
func (m *DeviceManager) EnsureClient(ctx context.Context, deviceID string) (*DeviceInstance, error) {
	if m == nil {
		return nil, fmt.Errorf("device manager not initialized")
	}

	// Only CreateDevice and startup reconciliation may register slots. Resolving
	// by a bare JID here would also let a login target a sibling companion.
	inst, ok := m.GetDeviceForRequest(ctx, deviceID)
	if !ok || inst == nil {
		return nil, pkgError.ErrDeviceNotFound
	}
	inst.ensureMu.Lock()
	defer inst.ensureMu.Unlock()
	if current, _ := m.GetDevice(deviceID); current != inst {
		return nil, pkgError.ErrDeviceNotFound
	}

	if inst.GetChatStorage() == nil {
		inst.SetChatStorage(newDeviceChatStorage(deviceID, m.storage))
	}
	if existing := inst.GetClient(); existing != nil {
		// This includes the startup client adopted from a companion JID.
		if !existing.IsConnected() {
			if err := m.applyClientProxy(existing, deviceID, inst.VoiceCalls(existing)); err != nil {
				existing.Disconnect()
				return nil, err
			}
		}
		inst.UpdateStateFromClient()
		return inst, nil
	}

	// Avoid restoring keys for a failed logout. Recheck under the attachment lock below.
	m.mu.RLock()
	pending := inst.logoutPending
	m.mu.RUnlock()
	if pending {
		return nil, errLogoutPending
	}

	storeDevice, err := m.getOrCreateStoreDevice(ctx, inst)
	if err != nil {
		return nil, err
	}

	configureDeviceProps()

	if err := m.configureKeysStore(ctx, storeDevice); err != nil {
		return nil, fmt.Errorf("failed to configure keys store: %w", err)
	}

	baseLogger := waLog.Stdout(fmt.Sprintf("Client-%s", deviceID), config.WhatsappLogLevel, true)
	client := whatsmeow.NewClient(storeDevice, newFilteredLogger(baseLogger))
	calls := m.registerHandlers(client)
	if err := m.applyClientProxy(client, deviceID, calls); err != nil {
		return nil, err
	}
	client.EnableAutoReconnect = true
	client.AutoTrustIdentity = true

	m.mu.Lock()
	defer m.mu.Unlock()
	if inst.logoutPending {
		return nil, errLogoutPending
	}
	// The slot may have been removed or replaced while its store was loading.
	if m.devices[deviceID] != inst {
		return nil, pkgError.ErrDeviceNotFound
	}
	if inst.GetClient() == nil {
		inst.setClient(client, calls)
		m.attachClientLocked(inst, client)
	}
	return inst, nil
}

func (m *DeviceManager) getOrCreateStoreDevice(ctx context.Context, inst *DeviceInstance) (*store.Device, error) {
	if m.store == nil {
		return nil, fmt.Errorf("store container is nil")
	}

	// A persisted companion identity takes priority over a JID-shaped slot ID.
	candidate := storeIdentity(inst)
	if candidate == "" {
		candidate = inst.ID()
	}
	if jid, err := types.ParseJID(candidate); err == nil && jid.User != "" {
		requireLink := false
		if m.storage != nil && (inst.ADJID() == "" || jid.Device == 0) {
			requireLink, err = m.storage.HasDeviceAPIKeys(ctx)
			if err != nil {
				return nil, fmt.Errorf("check device API keys before restoring session: %w", err)
			}
			if requireLink && inst.ADJID() == "" {
				return m.store.NewDevice(), nil
			}
		}
		var dev *store.Device
		if requireLink {
			// A stored Device-0 identity can match its own row only. The
			// single companion fallback might select a quarantined session.
			dev, err = m.store.GetDevice(ctx, jid)
		} else {
			dev, err = findStoreDeviceByJID(ctx, m.store, jid)
		}
		if err != nil {
			return nil, err
		}
		if dev != nil && dev.ID != nil {
			// Never hand a slot a session already claimed by a sibling (#760).
			if !m.companionClaimedByOther(inst.ID(), dev.ID.String()) {
				return dev, nil
			}
			logrus.Warnf("[DEVICE_MANAGER] companion session %s is claimed by another slot; giving %s a fresh session", dev.ID.String(), inst.ID())
		}
	}

	return m.store.NewDevice(), nil
}

// companionClaimedByOther reports whether a slot other than deviceID has recorded the
// given companion identity as its own.
func (m *DeviceManager) companionClaimedByOther(deviceID, adJID string) bool {
	if adJID == "" {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, inst := range m.devices {
		if id != deviceID && inst != nil && inst.ADJID() == adJID {
			return true
		}
	}
	return false
}

func findStoreDeviceByJID(ctx context.Context, container *sqlstore.Container, jid types.JID) (*store.Device, error) {
	if container == nil || jid.IsEmpty() {
		return nil, nil
	}

	if dev, err := container.GetDevice(ctx, jid); err != nil {
		return nil, err
	} else if dev != nil {
		return dev, nil
	}

	// A JID with an explicit device suffix identifies one exact companion session; a
	// miss means that session is gone. Falling back to bare-number matching here could
	// silently return a sibling companion of the same number (issue #760).
	if jid.Device != 0 {
		return nil, nil
	}

	devices, err := container.GetAllDevices(ctx)
	if err != nil {
		return nil, err
	}

	// Bare-number lookup (legacy slots that never stored the AD JID): resolve only
	// when it is unambiguous. Several companion rows for one number → never guess.
	var matches []*store.Device
	targetJID := jid.ToNonAD().String()
	for _, dev := range devices {
		if dev != nil && dev.ID != nil && dev.ID.ToNonAD().String() == targetJID {
			matches = append(matches, dev)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		logrus.Warnf("[DEVICE_MANAGER] %d companion sessions match %s; refusing to guess (re-pair the slot or purge the orphans)", len(matches), targetJID)
	}
	return nil, nil
}

var devicePropsOnce sync.Once

// configureDeviceProps sets the process-wide properties whatsmeow sends when a
// device pairs. It runs once, before the first client starts: devices are
// created concurrently and whatsmeow marshals store.DeviceProps without a lock.
func configureDeviceProps() {
	devicePropsOnce.Do(func() {
		osName := config.DeviceName
		store.DeviceProps.PlatformType = &config.AppPlatform
		store.DeviceProps.Os = &osName
		applyFullHistorySyncProps(store.DeviceProps)
	})
}

// GetStorage returns the chat storage repository.
func (m *DeviceManager) GetStorage() domainChatStorage.IChatStorageRepository {
	if m == nil {
		return nil
	}
	return m.storage
}
