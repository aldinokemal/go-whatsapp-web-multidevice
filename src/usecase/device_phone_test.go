package usecase

import (
	"encoding/json"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestDevicePhoneNumberJSON(t *testing.T) {
	id := types.NewADJID("6280000000000", types.WhatsAppDomain, 7)
	inst := whatsapp.NewDeviceInstance("sales", &whatsmeow.Client{Store: &store.Device{ID: &id}}, nil)
	data, err := json.Marshal(convertInstance(inst))
	require.NoError(t, err)
	require.Contains(t, string(data), `"phone_number":"6280000000000"`)

	inst.ResetClient()
	data, err = json.Marshal(convertInstance(inst))
	require.NoError(t, err)
	require.NotContains(t, string(data), `"phone_number"`)
}
