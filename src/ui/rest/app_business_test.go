package rest

import (
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
)

func TestIsBusinessAccount(t *testing.T) {
	cases := []struct {
		platform string
		business string
		want     bool
	}{
		{platform: "smbi", want: true},
		{platform: "smba", want: true},
		{platform: "iphone", business: "Acme", want: true},
		{platform: "iphone", want: false},
		{platform: "android", want: false},
	}
	for _, tc := range cases {
		client := &whatsmeow.Client{Store: &store.Device{Platform: tc.platform, BusinessName: tc.business}}
		device := whatsapp.NewDeviceInstance("owner", client, nil)
		if got := isBusinessAccount(device); got != tc.want {
			t.Fatalf("isBusinessAccount(platform=%q, business=%q) = %v, want %v", tc.platform, tc.business, got, tc.want)
		}
	}
}
