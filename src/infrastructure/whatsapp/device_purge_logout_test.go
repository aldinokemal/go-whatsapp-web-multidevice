package whatsapp

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// The phone can end the session while a delete waits for other work on the
// slot. The delete was accepted for a paired device and must take its history.
func TestPurgeKeepsAccountWhenPhoneLogsOutWhileWaiting(t *testing.T) {
	for name, hold := range map[string]func(*DeviceInstance) (func(), bool){
		"login gate": (*DeviceInstance).TryLockLogin,
		"send drain": func(slot *DeviceInstance) (func(), bool) { return slot.PairedSender().BeginSend() },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				storage := &keepSlotStubStorage{}
				manager := NewDeviceManager(nil, nil, storage)
				slot := companionInstance("sales", "12025550101", 7)
				account := slot.JID()
				require.NoError(t, manager.AddDevice(slot))
				release, ok := hold(slot)
				require.True(t, ok)

				done := make(chan error, 1)
				go func() { done <- manager.PurgeDevice(t.Context(), slot.ID()) }()
				synctest.Wait()
				slot.TriggerLoggedOut()
				release()
				require.NoError(t, <-done)
				require.Contains(t, storage.deletedData, account)
			})
		})
	}
}

// An explicit logout ahead of the delete still keeps the history.
func TestPurgeQueuedBehindLogoutKeepsHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		storage := &keepSlotStubStorage{}
		manager := NewDeviceManager(nil, nil, storage)
		session := companionInstance("sales", "12025550101", 7).GetClient().Store
		slot := NewDeviceInstance("sales", whatsmeow.NewClient(session, nil), nil)
		account := slot.JID()
		require.NoError(t, manager.AddDevice(slot))
		finish, ok := slot.PairedSender().BeginSend()
		require.True(t, ok)

		loggedOut, purged := make(chan error, 1), make(chan error, 1)
		go func() { loggedOut <- manager.LogoutDeviceKeepSlot(t.Context(), slot.ID()) }()
		synctest.Wait()
		go func() { purged <- manager.PurgeDevice(t.Context(), slot.ID()) }()
		synctest.Wait()
		finish()
		require.NoError(t, <-loggedOut)
		require.NoError(t, <-purged)
		require.NotContains(t, storage.deletedData, account)
	})
}

// A cancelled delete leaves a working device. Its next logout from the phone is
// an ordinary one and must not block pairing the slot again.
func TestLogoutAfterCancelledPurgeResetsSlot(t *testing.T) {
	manager := NewDeviceManager(newTestSQLStore(t), nil, eventTestStore(t))
	slot := companionInstance("sales", "12025550101", 7)
	require.NoError(t, manager.AddDevice(slot))
	finish, ok := slot.PairedSender().BeginSend()
	require.True(t, ok)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, manager.PurgeDevice(ctx, slot.ID()), context.DeadlineExceeded)
	finish()
	require.NotNil(t, slot.PairedSender())

	slot.TriggerLoggedOut()
	require.Empty(t, slot.JID())
	_, err := manager.EnsureClient(t.Context(), slot.ID())
	require.NoError(t, err)
}

// phoneLogoutAt ends the session from the phone at one storage step of a purge.
type phoneLogoutAt struct {
	domainChatStorage.IChatStorageRepository
	step   string
	logout func()
}

func (r *phoneLogoutAt) reached(step string) {
	if r.step == step {
		r.step = ""
		r.logout()
	}
}

func (r *phoneLogoutAt) HasDeviceAPIKeys(ctx context.Context) (bool, error) {
	r.reached("key lookup")
	return r.IChatStorageRepository.HasDeviceAPIKeys(ctx)
}

func (r *phoneLogoutAt) UpdateDeviceSession(record *domainChatStorage.DeviceRecord) (bool, error) {
	r.reached("session write")
	return r.IChatStorageRepository.UpdateDeviceSession(record)
}

func (r *phoneLogoutAt) MarkDevicePurge(ctx context.Context, id string, createdAt time.Time, account string) error {
	err := r.IChatStorageRepository.MarkDevicePurge(ctx, id, createdAt, account)
	r.reached("purge mark")
	return err
}

func TestPurgeRemovesHistoryWhenPhoneLogsOutMidway(t *testing.T) {
	const peer = "12025550105@s.whatsapp.net"
	for _, step := range []string{"key lookup", "session write", "purge mark"} {
		for _, interrupted := range []bool{false, true} {
			name := step
			if interrupted {
				name += " then retry"
			}
			t.Run(name, func(t *testing.T) {
				ctx := t.Context()
				primary := newTestSQLStore(t)
				repo := &phoneLogoutAt{IChatStorageRepository: &failPurgeOnce{eventTestStore(t), interrupted}}
				manager := NewDeviceManager(primary, nil, repo)
				jid := types.NewADJID("12025550114", types.WhatsAppDomain, 9)
				account := jid.ToNonAD().String()
				device := newTestStoreDevice(primary, jid, "")
				require.NoError(t, device.Save(ctx))
				// Only an alias with an @ takes the stricter path of a keyed server.
				slot := NewDeviceInstance("sales@example.test", whatsmeow.NewClient(device, nil), repo)
				require.NoError(t, manager.AddDevice(slot))
				changed, err := repo.SetDeviceAPIKey(ctx, domainChatStorage.DeviceAPIKey{
					DeviceID: slot.ID(), CreatedAt: slot.CreatedAt(), Hash: "fixture", Scopes: "whatsapp:read",
				}, "")
				require.NoError(t, err)
				require.True(t, changed)
				require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: account, JID: peer, Name: "fixture"}))
				repo.step, repo.logout = step, slot.TriggerLoggedOut

				err = manager.PurgeDevice(ctx, slot.ID())
				require.Empty(t, repo.step, "the logout must land inside the purge")
				if interrupted {
					require.ErrorContains(t, err, "interrupted purge")
					_, err = manager.EnsureClient(ctx, slot.ID())
					require.ErrorIs(t, err, errLogoutPending)
					err = manager.PurgeDevice(ctx, slot.ID())
				}
				require.NoError(t, err)
				chat, err := repo.GetChatByDevice(account, peer)
				require.NoError(t, err)
				require.Nil(t, chat)
				_, registered := manager.GetDevice(slot.ID())
				require.False(t, registered)
			})
		}
	}
}
