package whatsapp

import (
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestDevicePhoneNumberFromIdentity(t *testing.T) {
	const number = "6280000000000"
	inst := &DeviceInstance{id: "sales", jid: number + "@s.whatsapp.net"}
	if got := inst.PhoneNumber(); got != number {
		t.Errorf("restored slot: got %q, want %q", got, number)
	}

	inst.ResetClient()
	if got := inst.PhoneNumber(); got != "" {
		t.Errorf("logged out: got %q", got)
	}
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
		if got := inst.PhoneNumber(); got != tc.want {
			t.Errorf("JID %s: got %q, want %q", tc.jid, got, tc.want)
		}
	}
}
