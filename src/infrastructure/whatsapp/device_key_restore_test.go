package whatsapp

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
)

type unavailableKeyRegistry struct {
	chatstorage.IChatStorageRepository
}

func (unavailableKeyRegistry) HasDeviceAPIKeys(context.Context) (bool, error) {
	return false, errors.New("key lookup failed")
}

func TestDeviceAPIKeyLogoutChecksPolicyBeforeUnlink(t *testing.T) {
	ctx := t.Context()
	primary, repo := newTestSQLStore(t), eventTestStore(t)
	jid := types.NewADJID("12025550108", types.WhatsAppDomain, 9)
	stored := newTestStoreDevice(primary, jid, "paired")
	require.NoError(t, stored.Save(ctx))
	client := whatsmeow.NewClient(stored, nil)
	manager := NewDeviceManager(primary, nil, unavailableKeyRegistry{repo})
	// A JID-shaped alias needs the key policy even for a paired client.
	slot := NewDeviceInstance("sales@example.test", client, repo)
	require.NoError(t, manager.AddDevice(slot))
	require.False(t, client.DangerousInternals().IsExpectedDisconnect())

	require.ErrorContains(t, manager.LogoutDeviceKeepSlot(ctx, slot.ID()), "key lookup failed")
	// Disconnect sets this flag even on our offline fixture.
	require.False(t, client.DangerousInternals().IsExpectedDisconnect())
	require.Same(t, client, slot.GetClient())
	require.Equal(t, jid.String(), slot.ADJID())
	remaining, err := primary.GetDevice(ctx, jid)
	require.NoError(t, err)
	require.NotNil(t, remaining)
}

func TestDeviceAPIKeyCleanupLookupFailure(t *testing.T) {
	ctx := t.Context()
	primary, repo := newTestSQLStore(t), eventTestStore(t)
	jid := types.NewADJID("12025550106", types.WhatsAppDomain, 7)
	require.NoError(t, newTestStoreDevice(primary, jid, "pending").Save(ctx))
	manager := NewDeviceManager(primary, nil, unavailableKeyRegistry{repo})
	slot := &DeviceInstance{id: "stale", jid: jid.ToNonAD().String(), registryOnly: true}
	require.NoError(t, manager.AddDevice(slot))
	require.ErrorContains(t, manager.LogoutDeviceKeepSlot(ctx, slot.ID()), "key lookup failed")
	require.ErrorContains(t, manager.PurgeDevice(ctx, slot.ID()), "key lookup failed")
	remaining, err := primary.GetDevice(ctx, jid)
	require.NoError(t, err)
	require.NotNil(t, remaining)
	require.Equal(t, jid.ToNonAD().String(), slot.JID())
}

// WhatsApp already ended this session. A failed key lookup must not leave
// its dead client and identity attached to the slot.
func TestDeviceAPIKeyRemoteLogoutDetachesOnLookupFailure(t *testing.T) {
	ctx := t.Context()
	primary, repo := newTestSQLStore(t), eventTestStore(t)
	stored := newTestStoreDevice(primary, types.NewADJID("12025550109", types.WhatsAppDomain, 9), "paired")
	require.NoError(t, stored.Save(ctx))
	manager := NewDeviceManager(primary, nil, unavailableKeyRegistry{repo})
	slot := NewDeviceInstance("sales@example.test", whatsmeow.NewClient(stored, nil), repo)
	require.NoError(t, manager.AddDevice(slot))

	slot.TriggerLoggedOut()
	require.Nil(t, slot.GetClient())
	require.Empty(t, slot.ConnectionStatus().JID)
	_, err := manager.EnsureClient(ctx, slot.ID())
	require.ErrorIs(t, err, errLogoutPending)

	manager.storage = repo
	require.NoError(t, manager.LogoutDeviceKeepSlot(ctx, slot.ID()))
	require.Empty(t, slot.ADJID())
	next, err := manager.EnsureClient(ctx, slot.ID())
	require.NoError(t, err)
	require.Nil(t, next.GetClient().Store.ID)
}

// Pairing and login swap the client while schedule controls reserve the slot.
func TestScheduleChangeDuringPairing(t *testing.T) {
	paired := whatsmeow.NewClient(newTestStoreDevice(newTestSQLStore(t), types.NewADJID("12025550113", types.WhatsAppDomain, 2), ""), nil)
	slot := NewDeviceInstance("sales", nil, nil)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				slot.SetClient(paired)
				slot.ResetClient()
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for range 20_000 {
		release, ok := slot.BeginScheduleChange()
		require.True(t, ok)
		release()
	}
}

// The registry still names the exact companion after its session row is gone.
// Purge must not report success and leave that account's history behind.
func TestDeviceAPIKeyPurgeWithoutSessionRow(t *testing.T) {
	zero := types.NewJID("12025550110", types.DefaultUserServer)
	for alias, companion := range map[string]types.JID{
		"device-zero":        zero,
		"sales@example.test": types.NewADJID(zero.User, types.WhatsAppDomain, 6),
	} {
		t.Run(alias, func(t *testing.T) {
			ctx := t.Context()
			primary, repo := newTestSQLStore(t), eventTestStore(t)
			record := &chatstorage.DeviceRecord{DeviceID: alias, JID: zero.String(), ADJID: companion.String()}
			require.NoError(t, repo.SaveDeviceRecord(record))
			changed, err := repo.SetDeviceAPIKey(ctx, chatstorage.DeviceAPIKey{
				DeviceID: alias, CreatedAt: record.CreatedAt, Hash: "fixture", Scopes: "whatsapp:read",
			}, "")
			require.NoError(t, err)
			require.True(t, changed)
			const peer = "12025550105@s.whatsapp.net"
			require.NoError(t, repo.StoreChat(&chatstorage.Chat{DeviceID: zero.String(), JID: peer, Name: "fixture"}))
			manager := NewDeviceManager(primary, nil, repo)
			require.NoError(t, manager.LoadExistingDevices(ctx))
			require.NoError(t, manager.PurgeDevice(ctx, alias))
			chat, err := repo.GetChatByDevice(zero.String(), peer)
			require.NoError(t, err)
			require.Nil(t, chat)
		})
	}
}

// PairSuccess can fail to reach the registry while the slot is already paired.
func TestDeviceAPIKeyPurgeAfterFailedPairingWrite(t *testing.T) {
	ctx := t.Context()
	primary, repo := newTestSQLStore(t), eventTestStore(t)
	manager := NewDeviceManager(primary, nil, repo)
	slot, err := manager.CreateDevice(ctx, device.AddRequest{DeviceID: "sales@example.test"})
	require.NoError(t, err)
	changed, err := repo.SetDeviceAPIKey(ctx, chatstorage.DeviceAPIKey{
		DeviceID: slot.ID(), CreatedAt: slot.CreatedAt(), Hash: "fixture", Scopes: "whatsapp:session",
	}, "")
	require.NoError(t, err)
	require.True(t, changed)
	jid := types.NewADJID("12025550111", types.WhatsAppDomain, 4)
	require.NoError(t, newTestStoreDevice(primary, jid, "paired").Save(ctx))
	manager.applyStoreJID(slot, jid)
	const peer = "12025550105@s.whatsapp.net"
	account := jid.ToNonAD().String()
	require.NoError(t, repo.StoreChat(&chatstorage.Chat{DeviceID: account, JID: peer, Name: "fixture"}))

	// Interrupt the purge after unlinking. The restart must still know the account.
	manager.storage = &failPurgeOnce{repo, true}
	require.ErrorContains(t, manager.PurgeDevice(ctx, slot.ID()), "interrupted purge")
	manager = NewDeviceManager(primary, nil, repo)
	require.NoError(t, manager.LoadExistingDevices(ctx))
	require.NoError(t, manager.PurgeDevice(ctx, slot.ID()))
	chat, err := repo.GetChatByDevice(account, peer)
	require.NoError(t, err)
	require.Nil(t, chat)
	rows, err := primary.GetAllDevices(ctx)
	require.NoError(t, err)
	require.Empty(t, rows)
}

// Startup records the companion of an older slot before any key can exist, so
// issuing one for another slot cannot quarantine it.
func TestDeviceAPIKeyKeepsBackfilledLegacySlot(t *testing.T) {
	ctx := t.Context()
	primary, repo := newTestSQLStore(t), eventTestStore(t)
	jid := types.NewADJID("12025550112", types.WhatsAppDomain, 8)
	require.NoError(t, newTestStoreDevice(primary, jid, "legacy").Save(ctx))
	require.NoError(t, repo.SaveDeviceRecord(&chatstorage.DeviceRecord{DeviceID: "legacy", JID: jid.ToNonAD().String()}))
	manager := NewDeviceManager(primary, nil, repo)
	require.NoError(t, manager.LoadExistingDevices(ctx))
	other, err := manager.CreateDevice(ctx, device.AddRequest{DeviceID: "sales"})
	require.NoError(t, err)
	changed, err := repo.SetDeviceAPIKey(ctx, chatstorage.DeviceAPIKey{
		DeviceID: other.ID(), CreatedAt: other.CreatedAt(), Hash: "fixture", Scopes: "whatsapp:read",
	}, "")
	require.NoError(t, err)
	require.True(t, changed)

	reloaded := NewDeviceManager(primary, nil, repo)
	require.NoError(t, reloaded.LoadExistingDevices(ctx))
	legacy, err := reloaded.EnsureClient(ctx, "legacy")
	require.NoError(t, err)
	require.Equal(t, jid, legacy.GetClient().Store.GetJID())
}

type failedPairRegistry struct {
	chatstorage.IChatStorageRepository
}

func (failedPairRegistry) UpdateDeviceSession(*chatstorage.DeviceRecord) (bool, error) {
	return false, errors.New("failed pairing write")
}

func TestDeviceAPIKeyCleanupExactDeviceZero(t *testing.T) {
	for _, action := range []string{"logout", "purge"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			primary, keys, repo := newTestSQLStore(t), newTestSQLStore(t), eventTestStore(t)
			sibling := types.NewADJID("12025550107", types.WhatsAppDomain, 7)
			zero := sibling.ToNonAD()
			for _, db := range []*sqlstore.Container{primary, keys} {
				require.NoError(t, newTestStoreDevice(db, zero, "zero").Save(ctx))
				require.NoError(t, newTestStoreDevice(db, sibling, "sibling").Save(ctx))
			}
			record := &chatstorage.DeviceRecord{DeviceID: "zero", JID: zero.String(), ADJID: zero.String()}
			require.NoError(t, repo.SaveDeviceRecord(record))
			changed, err := repo.SetDeviceAPIKey(ctx, chatstorage.DeviceAPIKey{
				DeviceID: record.DeviceID, CreatedAt: record.CreatedAt, Hash: "fixture", Scopes: "whatsapp:session",
			}, "")
			require.NoError(t, err)
			require.True(t, changed)
			dm := NewDeviceManager(primary, keys, repo)
			require.NoError(t, dm.LoadExistingDevices(ctx))
			if action == "logout" {
				require.NoError(t, dm.LogoutDeviceKeepSlot(ctx, record.DeviceID))
			} else {
				require.NoError(t, dm.PurgeDevice(ctx, record.DeviceID))
			}
			for _, db := range []*sqlstore.Container{primary, keys} {
				rows, err := db.GetAllDevices(ctx)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.Equal(t, sibling, *rows[0].ID)
			}
		})
	}
}

func TestDeviceAPIKeyCleanupPreservesUnlinkedSessions(t *testing.T) {
	for _, action := range []string{"logout", "purge", "purge-jid-alias", "bare-companion"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			primary, keys, repo := newTestSQLStore(t), newTestSQLStore(t), eventTestStore(t)
			jid := types.NewADJID("12025550104", types.WhatsAppDomain, 7)
			account := jid.ToNonAD().String()
			require.NoError(t, newTestStoreDevice(primary, jid, "pending").Save(ctx))
			require.NoError(t, newTestStoreDevice(keys, jid, "pending").Save(ctx))
			manager := NewDeviceManager(primary, keys, repo)
			protected, err := manager.CreateDevice(ctx, device.AddRequest{DeviceID: "sales"})
			require.NoError(t, err)
			changed, err := repo.SetDeviceAPIKey(ctx, chatstorage.DeviceAPIKey{
				DeviceID: protected.ID(), CreatedAt: protected.CreatedAt(), Hash: "fixture", Scopes: "whatsapp:session",
			}, "")
			require.NoError(t, err)
			require.True(t, changed)
			stale := &chatstorage.DeviceRecord{DeviceID: "stale", JID: account}
			if action == "purge-jid-alias" {
				stale.DeviceID, stale.JID = account, ""
			} else if action == "bare-companion" {
				stale.ADJID = account
			}
			require.NoError(t, repo.SaveDeviceRecord(stale))
			const peer = "12025550105@s.whatsapp.net"
			require.NoError(t, repo.StoreChat(&chatstorage.Chat{DeviceID: account, JID: peer, Name: "pending"}))
			reloaded := NewDeviceManager(primary, keys, repo)
			require.NoError(t, reloaded.LoadExistingDevices(ctx))
			if action == "bare-companion" {
				instance, err := reloaded.EnsureClient(ctx, stale.DeviceID)
				require.NoError(t, err)
				require.Nil(t, instance.GetClient().Store.ID)
			}
			if action == "logout" {
				require.NoError(t, reloaded.LogoutDeviceKeepSlot(ctx, stale.DeviceID))
			} else {
				require.NoError(t, reloaded.PurgeDevice(ctx, stale.DeviceID))
			}
			chat, err := repo.GetChatByDevice(account, peer)
			require.NoError(t, err)
			require.NotNil(t, chat)
			remaining, err := primary.GetDevice(ctx, jid)
			require.NoError(t, err)
			require.NotNil(t, remaining)
			remaining, err = keys.GetDevice(ctx, jid)
			require.NoError(t, err)
			require.NotNil(t, remaining)
		})
	}
}

func TestDeviceAPIKeyQuarantinesUnlinkedSessions(t *testing.T) {
	for _, startup := range []bool{true, false} {
		name := "orphan"
		if startup {
			name = "preloaded"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			container, repo := newTestSQLStore(t), eventTestStore(t)
			first := NewDeviceManager(container, nil, failedPairRegistry{repo})
			slot, err := first.CreateDevice(ctx, device.AddRequest{DeviceID: "sales"})
			require.NoError(t, err)
			changed, err := repo.SetDeviceAPIKey(ctx, chatstorage.DeviceAPIKey{
				DeviceID: slot.ID(), CreatedAt: slot.CreatedAt(), Hash: "fixture", Scopes: "whatsapp:session",
			}, "")
			require.NoError(t, err)
			require.True(t, changed)

			// whatsmeow commits the session before dispatching PairSuccess.
			// The slot write fails, so only the WhatsApp store knows the new JID.
			jid := types.NewADJID("12025550102", types.WhatsAppDomain, 4)
			stored := newTestStoreDevice(container, jid, "pending")
			require.NoError(t, stored.Save(ctx))
			first.applyStoreJID(slot, jid)
			_, err = first.storage.UpdateDeviceSession(slot.deviceRecord())
			require.Error(t, err)
			_, err = first.CreateDevice(ctx, device.AddRequest{DeviceID: "other"})
			require.NoError(t, err)
			confirmed := types.NewADJID("12025550103", types.WhatsAppDomain, 5)
			require.NoError(t, newTestStoreDevice(container, confirmed, "linked").Save(ctx))
			require.NoError(t, repo.SaveDeviceRecord(&chatstorage.DeviceRecord{
				DeviceID: "linked", JID: confirmed.ToNonAD().String(), ADJID: confirmed.String(),
			}))

			reloaded := NewDeviceManager(container, nil, repo)
			if startup {
				reloaded.EnsureDefault(NewDeviceInstance(jid.String(), whatsmeow.NewClient(stored, nil), repo))
			}
			require.NoError(t, reloaded.LoadExistingDevices(ctx))
			for _, alias := range []string{jid.String(), jid.ToNonAD().String()} {
				_, _, err := reloaded.ResolveDevice(alias)
				require.Error(t, err, "orphan session accessible using %s", alias)
			}
			records, err := repo.ListDeviceRecords()
			require.NoError(t, err)
			require.Len(t, records, 3)
			for _, rec := range records {
				if rec.DeviceID == "linked" {
					continue
				}
				require.Empty(t, rec.ADJID)
				require.Empty(t, rec.JID)
			}
			stillStored, err := container.GetDevice(ctx, jid)
			require.NoError(t, err)
			require.NotNil(t, stillStored)
			linked, err := reloaded.EnsureClient(ctx, "linked")
			require.NoError(t, err)
			require.Equal(t, confirmed, linked.GetClient().Store.GetJID())
			for _, id := range []string{"other", jid.String(), jid.ToNonAD().String()} {
				if id != "other" {
					_, err = reloaded.CreateDevice(ctx, device.AddRequest{DeviceID: id})
					require.NoError(t, err)
				}
				attached, err := reloaded.EnsureClient(ctx, id)
				require.NoError(t, err)
				require.Nil(t, attached.GetClient().Store.ID)
			}
		})
	}
}

func TestDeviceAPIKeyDoesNotAdoptUnclaimedSession(t *testing.T) {
	jid := types.NewADJID("12025550101", types.WhatsAppDomain, 3)
	for _, tc := range []struct {
		alias         string
		startupClient bool
		paired        bool
		keyed         bool
	}{
		{"sales", false, false, true},
		{jid.ToNonAD().String(), false, false, true},
		{jid.String(), true, false, true},
		{"confirmed", true, true, true},
		{"legacy", false, false, false},
	} {
		t.Run(tc.alias, func(t *testing.T) {
			ctx := t.Context()
			container, repo := newTestSQLStore(t), eventTestStore(t)
			manager := NewDeviceManager(container, nil, repo)
			slot, err := manager.CreateDevice(ctx, device.AddRequest{DeviceID: tc.alias})
			require.NoError(t, err)
			if tc.keyed {
				updated, err := repo.SetDeviceAPIKey(ctx, chatstorage.DeviceAPIKey{
					DeviceID: slot.ID(), CreatedAt: slot.CreatedAt(), Hash: "fixture", Scopes: "whatsapp:session",
				}, "")
				require.NoError(t, err)
				require.True(t, updated)
			}
			require.NoError(t, newTestStoreDevice(container, jid, "other").Save(ctx))
			if tc.paired {
				manager.applyStoreJID(slot, jid)
				require.NoError(t, manager.persistInstanceRecord(slot))
			}
			if tc.keyed && !tc.paired {
				// Before a restart, EnsureClient may also try the alias as a JID.
				fresh, err := manager.getOrCreateStoreDevice(ctx, slot)
				require.NoError(t, err)
				require.Nil(t, fresh.ID)
			}

			reloaded := NewDeviceManager(container, nil, repo)
			if tc.startupClient {
				first, err := container.GetFirstDevice(ctx)
				require.NoError(t, err)
				reloaded.EnsureDefault(NewDeviceInstance(first.ID.String(), whatsmeow.NewClient(first, nil), repo))
			}
			require.NoError(t, reloaded.LoadExistingDevices(ctx))
			restored, err := reloaded.EnsureClient(ctx, tc.alias)
			require.NoError(t, err)
			if tc.keyed && !tc.paired {
				require.Empty(t, restored.JID())
				require.Empty(t, restored.ADJID())
				require.Nil(t, restored.GetClient().Store.ID)
			} else {
				require.Equal(t, jid, restored.GetClient().Store.GetJID())
			}
		})
	}
}

type remoteLogoutDuringUnlink struct {
	chatstorage.IChatStorageRepository
	fired atomic.Bool
	fire  func()
}

func (r *remoteLogoutDuringUnlink) HasDeviceAPIKeys(context.Context) (bool, error) {
	if r.fired.CompareAndSwap(false, true) {
		r.fire()
	}
	return false, nil
}

// The phone can unlink the session while an API logout is in flight. Its
// event resets the slot first, and the logout must still report success.
func TestLogoutSucceedsWhenRemoteLogoutWinsTheRace(t *testing.T) {
	eventTestBroadcast(t)
	primary := newTestSQLStore(t)
	repo := &remoteLogoutDuringUnlink{IChatStorageRepository: eventTestStore(t)}
	manager := NewDeviceManager(primary, nil, repo)
	jid := types.NewADJID("12025550112", types.WhatsAppDomain, 8)
	slot := NewDeviceInstance(jid.ToNonAD().String(), whatsmeow.NewClient(newTestStoreDevice(primary, jid, ""), nil), repo)
	require.NoError(t, manager.AddDevice(slot))
	repo.fire = slot.TriggerLoggedOut

	require.NoError(t, manager.LogoutDeviceKeepSlot(t.Context(), slot.ID()))
	require.Nil(t, slot.GetClient())
	require.Empty(t, slot.JID())

	// The remote logout already cleaned this slot. A failed store cleanup of
	// the API call must not leave it waiting for another logout.
	client := whatsmeow.NewClient(newTestStoreDevice(primary, jid, ""), nil)
	manager.mu.Lock()
	slot.SetClient(client)
	manager.attachClientLocked(slot, client)
	manager.mu.Unlock()
	repo.fired.Store(false)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, manager.LogoutDeviceKeepSlot(cancelled, slot.ID()), context.Canceled)
	_, err := manager.EnsureClient(t.Context(), slot.ID())
	require.NoError(t, err)
}

type lostPurgeAcknowledgement struct {
	chatstorage.IChatStorageRepository
	lost bool
}

func (r *lostPurgeAcknowledgement) PurgeDeviceData(id string, partitions ...string) error {
	if err := r.IChatStorageRepository.PurgeDeviceData(id, partitions...); err != nil || r.lost {
		return err
	}
	r.lost = true
	return errors.New("connection lost after commit")
}

// A committed purge can lose its acknowledgement. The retry finds no registry
// row left to mark and must finish instead of failing until a restart.
func TestDeviceAPIKeyPurgeRetryAfterLostAcknowledgement(t *testing.T) {
	ctx := t.Context()
	primary, repo := newTestSQLStore(t), eventTestStore(t)
	manager := NewDeviceManager(primary, nil, repo)
	slot, err := manager.CreateDevice(ctx, device.AddRequest{DeviceID: "sales@example.test"})
	require.NoError(t, err)
	// Another slot's key keeps the stricter ownership checks on after the purge.
	keyed, err := manager.CreateDevice(ctx, device.AddRequest{DeviceID: "support"})
	require.NoError(t, err)
	changed, err := repo.SetDeviceAPIKey(ctx, chatstorage.DeviceAPIKey{
		DeviceID: keyed.ID(), CreatedAt: keyed.CreatedAt(), Hash: "fixture", Scopes: "whatsapp:read",
	}, "")
	require.NoError(t, err)
	require.True(t, changed)
	jid := types.NewADJID("12025550113", types.WhatsAppDomain, 4)
	require.NoError(t, newTestStoreDevice(primary, jid, "paired").Save(ctx))
	manager.applyStoreJID(slot, jid)

	manager.storage = &lostPurgeAcknowledgement{IChatStorageRepository: repo}
	require.ErrorContains(t, manager.PurgeDevice(ctx, slot.ID()), "connection lost after commit")
	require.NoError(t, manager.PurgeDevice(ctx, slot.ID()))
	_, registered := manager.GetDevice(slot.ID())
	require.False(t, registered)
}

// LogoutDeviceKeepSlot cleans an idle slot for a caller that has already gone.
func TestLogoutIdleSlotAfterCallerCancelled(t *testing.T) {
	primary, repo := newTestSQLStore(t), eventTestStore(t)
	manager := NewDeviceManager(primary, nil, repo)
	slot, err := manager.CreateDevice(t.Context(), device.AddRequest{DeviceID: "sales@example.test"})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.NoError(t, manager.LogoutDeviceKeepSlot(ctx, slot.ID()))
}
