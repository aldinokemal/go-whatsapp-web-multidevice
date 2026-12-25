package whatsapp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/libsignal/ecc"
	"go.mau.fi/libsignal/keys/identity"
	"go.mau.fi/libsignal/keys/prekey"
	"go.mau.fi/libsignal/util/optional"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/util/keys"
)

// newOfferCall returns an outgoing call with a Signal session for each keyed
// device. The client has no socket, so every other device stays unkeyed.
func newOfferCall(t *testing.T, rung, keyed []types.JID) (*pluginCall, *whatsmeow.Client) {
	t.Helper()
	device := newTestStoreDevice(newTestSQLStore(t), types.NewADJID("15550000001", 0, 7), "")
	device.LID = types.NewJID("1", types.HiddenUserServer)
	require.NoError(t, device.Save(t.Context()))
	wa := whatsmeow.NewClient(device, nil)
	for _, jid := range keyed {
		id := keys.NewKeyPair()
		signed := id.CreateSignedPreKey(1)
		bundle := prekey.NewBundle(1, uint32(jid.Device), optional.NewEmptyUint32(), signed.KeyID,
			nil, ecc.NewDjbECPublicKey(*signed.Pub), *signed.Signature, identity.NewKey(ecc.NewDjbECPublicKey(*id.Pub)))
		_, _, err := wa.DangerousInternals().EncryptMessageForDevice(t.Context(), []byte("seed"), jid, bundle, nil, nil)
		require.NoError(t, err)
	}
	peer := types.NewJID("2", types.HiddenUserServer)
	c := newPluginCall(wa, "A", peer, peer, device.LID)
	t.Cleanup(c.Abort)
	c.devices = rung
	return c, wa
}

func TestVoiceOfferDevices(t *testing.T) {
	phone, web, desk := types.JID{User: "2", Server: "lid"}, types.JID{User: "2", Device: 3, Server: "lid"}, types.JID{User: "2", Device: 5, Server: "lid"}
	hosted := []types.JID{{User: "2", Device: 99, Server: types.HostedLIDServer}, {User: "2", Device: 99, Server: "lid"}, {User: "2", Server: types.HostedServer}}
	for _, tc := range []struct {
		name              string
		found, keyed, got []types.JID
		rung              []types.JID
		envelope          string
	}{
		{"every device", []types.JID{phone, web}, []types.JID{phone, web}, []types.JID{phone, web}, []types.JID{phone, web}, "destination"},
		{"one device", []types.JID{phone}, []types.JID{phone}, nil, []types.JID{phone}, "enc"},
		{"hosted companions", append([]types.JID{phone}, hosted...), append([]types.JID{phone}, hosted...), nil, []types.JID{phone}, "enc"},
		// The server still rings the unkeyed device, so the worker must be able to dismiss it.
		{"one broken companion", []types.JID{phone, web, desk}, []types.JID{phone, desk}, []types.JID{phone, desk}, []types.JID{phone, web, desk}, "destination"},
		{"single survivor stays addressed", []types.JID{phone, web}, []types.JID{web}, []types.JID{web}, []types.JID{phone, web}, "destination"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, wa := newOfferCall(t, tc.found, tc.keyed)
			require.NoError(t, c.seal(t.Context(), wa, make([]byte, 32)))
			require.Equal(t, tc.rung, c.devices)
			require.Equal(t, tc.envelope, c.envelope.Tag)
			var got []types.JID
			for _, to := range c.envelope.GetChildren() {
				require.Equal(t, "enc", to.GetChildren()[0].Tag)
				got = append(got, to.Attrs["jid"].(types.JID))
			}
			require.Equal(t, tc.got, got)
			require.NotEmpty(t, c.identity)
		})
	}
	for name, devices := range map[string][]types.JID{"unkeyed": {phone, web}, "hosted": hosted, "none": nil} {
		c, wa := newOfferCall(t, devices, nil)
		require.ErrorIs(t, c.seal(t.Context(), wa, make([]byte, 32)), errNoCallDevice, name)
	}
	c, wa := newOfferCall(t, []types.JID{phone}, []types.JID{phone})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, c.seal(ctx, wa, make([]byte, 32)), context.Canceled)
}
