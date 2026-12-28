package whatsapp

import (
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

func TestPurgeDrainsOnlyWritersOfDeletedPartitions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		storage := &keepSlotStubStorage{}
		manager := NewDeviceManager(nil, nil, storage)
		slot := companionInstance("sales", "12025550101", 7)
		account := slot.JID()
		manager.AddDevice(slot)
		manager.AddDevice(&DeviceInstance{id: "support", jid: account})
		manager.AddDevice(&DeviceInstance{id: "last", jid: account})
		manager.AddDevice(&DeviceInstance{id: "unrelated", jid: "12025550102@s.whatsapp.net"})

		original := slot.PairedSender()
		finish, ok := original.BeginSend()
		require.True(t, ok)
		write, ok := original.BeginSend()
		require.True(t, ok)
		slot.TriggerLoggedOut()
		slot.SetClient(companionInstance("sales", "12025550103", 8).GetClient())
		_, ok = original.BeginSend()
		require.False(t, ok, "a previous account cannot admit a new writer")
		newWrite, ok := slot.PairedSender().BeginSend()
		require.True(t, ok)
		defer newWrite()

		require.NoError(t, manager.PurgeDevice(t.Context(), "support"))
		require.NotContains(t, storage.deletedData, account, "another slot still owns the account")

		done := make(chan error, 1)
		go func() { done <- manager.PurgeDevice(t.Context(), "last") }()
		synctest.Wait()
		require.Empty(t, done)
		require.NoError(t, manager.PurgeDevice(t.Context(), "unrelated"))
		finish()
		synctest.Wait()
		require.Empty(t, done, "the writer still owns the original account")
		write()
		synctest.Wait()
		require.Len(t, done, 1, "the new account's writer must not delay the old purge")
		require.NoError(t, <-done)
		require.Contains(t, storage.deletedData, account)
	})
}
