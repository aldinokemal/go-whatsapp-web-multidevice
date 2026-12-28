package whatsapp

import (
	"context"
	"errors"
	"testing"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestDevicePhoneNumberFromIdentity(t *testing.T) {
	inst := NewDeviceInstance("sales", nil, nil)
	for _, tc := range []struct {
		jid  types.JID
		want string
	}{
		{types.NewADJID("6280000000001", types.WhatsAppDomain, 7), "6280000000001"},
		{types.NewJID("123456789", types.HiddenUserServer), ""},
		{types.NewJID("123456789", types.GroupServer), ""},
		{types.NewJID("invalid", types.DefaultUserServer), ""},
	} {
		inst.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &tc.jid}})
		require.Equal(t, tc.want, inst.PhoneNumber(), "JID %s", tc.jid)
	}
}

func TestDevicePhoneNumberAfterFailedLogoutSave(t *testing.T) {
	ctx := t.Context()
	container := newTestSQLStore(t)
	ad := types.NewADJID("6280000000002", types.WhatsAppDomain, 7)
	require.NoError(t, newTestStoreDevice(container, ad, "sales").Save(ctx))
	registry := &keepSlotStubStorage{deviceRecords: []*domainChatStorage.DeviceRecord{
		{DeviceID: "sales", JID: ad.ToNonAD().String(), ADJID: ad.String()},
	}}
	load := func() (*DeviceManager, *DeviceInstance) {
		manager := NewDeviceManager(container, nil, registry)
		require.NoError(t, manager.LoadExistingDevices(ctx))
		slot, ok := manager.GetDevice("sales")
		require.True(t, ok)
		return manager, slot
	}
	manager, slot := load()
	require.Equal(t, ad.User, slot.PhoneNumber())
	registry.saveErr = errors.New("disk full")
	require.ErrorIs(t, manager.LogoutDeviceKeepSlot(ctx, "sales"), registry.saveErr)
	assertStoreLacksJID(t, ctx, container, ad.ToNonAD().String())
	_, restored := load()
	jid, phone, _ := restored.Identity()
	require.Empty(t, jid)
	require.Empty(t, phone)
	restored.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &ad}})
	require.Equal(t, ad.User, restored.PhoneNumber())
}

func TestDevicePhoneNumberLogoutRetry(t *testing.T) {
	ctx := t.Context()
	container := newTestSQLStore(t)
	ad := types.NewADJID("6280000000003", types.WhatsAppDomain, 9)
	require.NoError(t, newTestStoreDevice(container, ad, "sales").Save(ctx))
	manager := NewDeviceManager(container, nil, nil)
	require.NoError(t, manager.LoadExistingDevices(ctx))
	slot, ok := manager.GetDevice(ad.ToNonAD().String())
	require.True(t, ok)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, manager.LogoutDeviceKeepSlot(cancelled, slot.ID()))
	require.Equal(t, ad.String(), slot.ADJID())
	jid, phone, _ := slot.Identity()
	require.Empty(t, jid)
	require.Empty(t, phone)
	_, err := manager.EnsureClient(ctx, slot.ID())
	require.ErrorIs(t, err, errLogoutPending)
	require.Nil(t, slot.GetClient())

	require.NoError(t, manager.LogoutDeviceKeepSlot(ctx, slot.ID()))
	assertStoreLacksJID(t, ctx, container, ad.ToNonAD().String())
	require.Empty(t, slot.PhoneNumber())
	fresh, err := manager.EnsureClient(ctx, slot.ID())
	require.NoError(t, err)
	require.Nil(t, fresh.GetClient().Store.ID)
}
