package whatsapp

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestPairedIdentityDuringRemoteLogout(t *testing.T) {
	// whatsmeow dispatches LoggedOut concurrently with deleting Store.ID.
	jid := types.NewADJID("12025550101", 0, 7)
	device := newTestStoreDevice(newTestSQLStore(t), jid, "sales")
	lid := types.NewADJID("71111", types.LIDDomain, 7)
	device.LID = lid
	require.NoError(t, device.Save(t.Context()))
	client := whatsmeow.NewClient(device, nil)
	slot := NewDeviceInstance("sales", client, nil)
	done := make(chan error, 1)
	go func() { done <- device.Delete(t.Context()) }()
	sender := slot.PairedSender()
	require.NotNil(t, sender)
	require.Regexp(t, "^3EB0[0-9A-F]{18}$", sender.GenerateMessageID())
	event := slot.eventDevice(client)
	slot.UpdateStateFromClient()
	require.NoError(t, <-done)
	require.Equal(t, jid.ToNonAD().String(), event.JID())
	require.Equal(t, lid, sender.LID())
	slot.ResetClient()
	require.True(t, slot.LID().IsEmpty())
	require.Equal(t, lid, sender.LID())
	require.Nil(t, slot.PairedSender())
	require.Equal(t, jid.ToNonAD().String(), sender.JID())
	require.Same(t, client, sender.GetClient())
}

func TestRestoredSenderAdoptsLIDOnConnection(t *testing.T) {
	jid := types.NewADJID("12025550101", 0, 7)
	device := newTestStoreDevice(newTestSQLStore(t), jid, "sales")
	device.LID = types.EmptyJID
	client := whatsmeow.NewClient(device, nil)
	slot := NewDeviceInstance("sales", client, nil)
	before := slot.PairedSender()
	device.LID = types.NewADJID("71111", types.LIDDomain, 7)
	connected := slot.snapshotForEvent(client, &events.Connected{})
	require.True(t, before.LID().IsEmpty())
	require.Equal(t, device.LID, connected.LID())
	require.Equal(t, device.LID, slot.PairedSender().LID())
	slot.SetClient(whatsmeow.NewClient(newTestSQLStore(t).NewDevice(), nil))
	require.True(t, slot.LID().IsEmpty())
}

func TestPairedSenderRequiresConfirmedClient(t *testing.T) {
	eventTestBroadcast(t)
	slot := companionInstance("sales", "12025550101", 7)
	original := slot.PairedSender()
	require.NotNil(t, original)
	client := whatsmeow.NewClient(newTestSQLStore(t).NewDevice(), nil)
	slot.SetClient(client)
	require.Nil(t, slot.PairedSender(), "a fresh client cannot use its predecessor's identity")

	paired := types.NewADJID("12025550102", 0, 2)
	client.Store.ID = &paired
	slot.UpdateStateFromClient()
	require.Nil(t, slot.PairedSender(), "the store ID is provisional until pairing succeeds")
	handler(t.Context(), slot, &events.PairSuccess{ID: paired})
	next := slot.PairedSender()
	require.NotNil(t, next)
	require.Same(t, client, next.GetClient())
	require.Equal(t, paired.ToNonAD().String(), next.JID())
	require.NotEqual(t, original.JID(), next.JID())
}

func TestPairingPublishesIdentityOnlyAfterConfirmation(t *testing.T) {
	for _, outcome := range []string{"success", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			eventTestBroadcast(t)
			ctx := t.Context()
			jid := types.NewADJID("12025550101", 0, 2)
			device := newTestStoreDevice(newTestSQLStore(t), jid, "")
			device.ID = nil
			client := whatsmeow.NewClient(device, nil)
			slot := NewDeviceInstance("sales", client, nil)

			// whatsmeow writes the ID before Save initializes Contacts. A poll
			// or unrelated event can run at any point before confirmation.
			device.ID = &jid
			device.Platform = "smba"
			done := make(chan error, 1)
			go func() { done <- device.Save(ctx) }()
			slot.UpdateStateFromClient()
			event := slot.eventDevice(client)
			require.NoError(t, <-done)
			require.Nil(t, event.PairedSender())
			require.Nil(t, slot.PairedSender())
			require.False(t, slot.ConnectionStatus().IsBusiness)
			account, phone, _ := slot.Identity()
			require.Empty(t, account)
			require.Empty(t, phone)

			if outcome == "rollback" {
				require.NoError(t, device.Delete(ctx))
				handler(ctx, slot, &events.PairError{ID: jid})
				require.Nil(t, slot.PairedSender())
				return
			}
			peer := types.NewJID("12025550102", types.DefaultUserServer)
			require.NoError(t, device.Contacts.PutContactName(ctx, peer, "Ada", "Ada Test"))
			handler(ctx, slot, &events.PairSuccess{ID: jid})
			sender := slot.PairedSender()
			require.NotNil(t, sender)
			require.True(t, sender.isBusiness)
			require.Equal(t, jid.ToNonAD().String(), sender.JID())
			ctx = ContextWithDevice(ctx, sender)
			require.Equal(t, "Ada Test", NewChatDisplayNameResolver(ctx, client).PrivateChatName(ctx, peer, "", peer.User))
		})
	}
}

func TestLogoutRespectsBusyLoginGate(t *testing.T) {
	manager := NewDeviceManager(nil, nil, nil)
	slot := NewDeviceInstance("sales", nil, nil)
	manager.AddDevice(slot)
	unlock, err := slot.LockLogin(t.Context())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = manager.LogoutDeviceKeepSlot(ctx, slot.ID())
	unlock()
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, manager.LogoutDeviceKeepSlot(t.Context(), slot.ID()))
}

func TestLogoutPreservesAdmittedSend(t *testing.T) {
	manager := NewDeviceManager(nil, nil, nil)
	device := newTestStoreDevice(newTestSQLStore(t), types.NewADJID("12025550101", 0, 7), "sales")
	client := whatsmeow.NewClient(device, nil)
	slot := NewDeviceInstance("sales", client, nil)
	manager.AddDevice(slot)
	sender := slot.PairedSender()
	finish, ok := sender.BeginSend()
	require.True(t, ok)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, manager.LogoutDeviceKeepSlot(ctx, slot.ID()), context.Canceled)
	require.Same(t, client, slot.GetClient())
	finish()
	require.NoError(t, manager.LogoutDeviceKeepSlot(t.Context(), slot.ID()))
	require.Nil(t, slot.PairedSender())
	_, ok = sender.BeginSend()
	require.False(t, ok, "logout invalidates the previous sender")
}

func TestSendDrainAdmitsOnlyExistingClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slot := companionInstance("sales", "12025550101", 7)
		claim := slot.PairedSender()
		finish, ok := claim.BeginSend()
		require.True(t, ok)
		drained := false
		go func() {
			resume, err := slot.drainSends(t.Context())
			if err == nil {
				drained = true
				resume()
			}
		}()
		synctest.Wait()
		_, ok = slot.PairedSender().BeginSend()
		require.False(t, ok, "new work cannot race a purge")
		write, ok := claim.PairedSender().BeginSend()
		require.True(t, ok, "the claimed attempt may hand off to its own writer")
		finish()
		synctest.Wait()
		require.False(t, drained)
		write()
		synctest.Wait()
		require.True(t, drained)
	})
}
