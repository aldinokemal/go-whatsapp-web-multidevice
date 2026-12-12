package usecase

import (
	"encoding/json"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestDevicePhoneNumberJSON(t *testing.T) {
	id := types.NewADJID("6280000000000", types.WhatsAppDomain, 7)
	inst := whatsapp.NewDeviceInstance("sales", &whatsmeow.Client{Store: &store.Device{ID: &id}}, nil)
	check := func(want string) {
		t.Helper()
		data, err := json.Marshal(convertInstance(inst))
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		got, ok := fields["phone_number"]
		if ok != (want != "") || (ok && got != want) {
			t.Fatalf("phone_number: got %v, present=%v, want %q", got, ok, want)
		}
	}
	check(id.User)
	inst.ResetClient()
	check("")
}
