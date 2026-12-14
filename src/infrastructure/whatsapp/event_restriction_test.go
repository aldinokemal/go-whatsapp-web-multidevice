package whatsapp

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type restrictionSwapRepo struct {
	deviceEventConfigRepo
	onPause func(string)
}

func (r restrictionSwapRepo) QueueBlastPause(account, _ string) {
	r.onPause(account)
}

func TestRestrictionEventRetainsAdmittedAccountDuringPause(t *testing.T) {
	eventTestBroadcast(t)
	got := captureDeviceWebhooks(t)
	for _, evt := range []any{&events.TemporaryBan{}, &events.NotifyAccountReachoutTimelock{IsActive: true}} {
		original := types.NewADJID("12025550100", 0, 2)
		replacement := types.NewADJID("12025550101", 0, 3)
		client := &whatsmeow.Client{Store: &store.Device{ID: &original}}
		slot := NewDeviceInstance("slot", client, nil)
		slot.SetChatStorage(restrictionSwapRepo{onPause: func(account string) {
			require.Equal(t, original.ToNonAD().String(), account)
			slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &replacement}})
		}})
		handleClientEvent(t.Context(), slot, client, evt)
		require.Equal(t, replacement.ToNonAD().String(), slot.JID())
		require.Equal(t, original.ToNonAD().String(), recvWebhook(t, got).body["device_jid"])
	}
}

func TestUnpairedRestrictionIgnoresRegistryHint(t *testing.T) {
	eventTestBroadcast(t)
	got := captureDeviceWebhooks(t)
	jid := types.NewADJID("12025550100", 0, 2)
	repo := restrictionSwapRepo{onPause: func(string) {
		t.Fatal("an unpaired client cannot restrict its previous account")
	}}
	slot := NewDeviceInstance("sales", &whatsmeow.Client{Store: &store.Device{ID: &jid}}, repo)
	unpaired := &whatsmeow.Client{Store: &store.Device{}}
	slot.SetClient(unpaired)
	require.NotEmpty(t, slot.JID(), "the slot still carries its routing hint")
	require.Nil(t, slot.PairedSender())
	handleClientEvent(t.Context(), slot, unpaired, &events.TemporaryBan{})
	require.Equal(t, "sales", recvWebhook(t, got).body["device_id"])
}
