package whatsapp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	"github.com/stretchr/testify/require"
	"go.mau.fi/libsignal/ecc"
	"go.mau.fi/libsignal/keys/identity"
	"go.mau.fi/libsignal/keys/prekey"
	"go.mau.fi/libsignal/util/optional"
	"go.mau.fi/whatsmeow"
	b "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/util/keys"
)

// heldToken keeps whatsmeow's background pruning away from the test database.
type heldToken struct{ token *store.PrivacyToken }

func (h heldToken) GetPrivacyToken(context.Context, types.JID) (*store.PrivacyToken, error) {
	return h.token, nil
}
func (heldToken) PutPrivacyTokens(context.Context, ...store.PrivacyToken) error { return nil }
func (heldToken) DeleteExpiredPrivacyTokens(context.Context, time.Time) (int64, error) {
	return 0, nil
}

// newOfferCall returns an outgoing call with a Signal session for each keyed
// device. The client has no socket, so every other device stays unkeyed.
func newOfferCall(t *testing.T, rung, keyed []types.JID) (*pluginCall, *whatsmeow.Client) {
	t.Helper()
	device := newTestStoreDevice(newTestSQLStore(t), types.NewADJID("15550000001", 0, 7), "")
	device.LID = types.NewJID("1", types.HiddenUserServer)
	require.NoError(t, device.Save(t.Context()))
	device.PrivacyTokens = heldToken{}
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

func TestVoiceOfferPrivacyToken(t *testing.T) {
	phone := types.JID{User: "2", Server: "lid"}
	for _, tc := range []struct {
		age  time.Duration
		want []byte
	}{{time.Hour, []byte("token")}, {40 * 24 * time.Hour, nil}} {
		c, wa := newOfferCall(t, []types.JID{phone}, []types.JID{phone})
		wa.Store.PrivacyTokens = heldToken{&store.PrivacyToken{User: phone, Token: []byte("token"), Timestamp: time.Now().Add(-tc.age)}}
		require.NoError(t, c.seal(t.Context(), wa, make([]byte, 32)))
		require.Equal(t, tc.want, c.privacy)
	}
}

func TestVoicePrivacyTokenAfterOffer(t *testing.T) {
	const week = 7 * 24 * 60 * 60
	now := time.Unix(1000*week+60, 0)
	for sent, due := range map[time.Time]bool{
		{}: true, time.Unix(1000*week-1, 0): true, time.Unix(1000*week, 0): false, now: false,
	} {
		require.Equal(t, due, privacyTokenDue(sent, now), sent)
	}

	self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
	c := newPluginCall(whatsmeow.NewClient(&store.Device{LID: self}, nil), "A", peer, peer, self)
	t.Cleanup(c.Abort)
	issued := 0
	c.issueToken = func() { issued++ }
	c.envelope = b.Node{Tag: "enc"}
	offer := wire.Message{ID: "A", To: "2@lid", Part: &wire.Part{Tag: "offer"}}
	c.request = "outgoing"
	c.send = func(context.Context, b.Node) error { return errors.New("offline") }
	require.Error(t, c.signal(offer))
	require.Zero(t, issued)
	c.seen = false
	c.send = func(context.Context, b.Node) error { return nil }
	require.NoError(t, c.signal(offer))
	require.NoError(t, c.signal(wire.Message{ID: "A", To: "2@lid", Part: &wire.Part{Tag: "transport"}}))
	// Error 463 is the refusal that the token prevents next time.
	v := &VoiceCalls{direct: true, current: &voiceSession{call: c}}
	v.rawCall(&b.Node{Tag: "ack", Attrs: b.Attrs{"class": "call", "type": "offer", "call-id": "A", "error": "463"}})
	require.Equal(t, 1, issued)
}

// An offer that is already over ends the ringing call it names, and the call's
// end code matches the terminate_reason of the call.offer webhook.
func TestVoiceEndedOffer(t *testing.T) {
	self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
	hint := []b.Node{{Tag: "terminate_hint", Attrs: b.Attrs{"terminate_reason": "rejected_elsewhere"}}}
	for name, tc := range map[string]struct {
		offer b.Node
		live  bool
		code  string
	}{
		"live":            {live: true},
		"hint alone":      {offer: b.Node{Content: hint}, live: true},
		"ended":           {offer: b.Node{Attrs: b.Attrs{"is_call_ended": "1"}}},
		"reason only":     {offer: b.Node{Attrs: b.Attrs{"terminate_reason": "timeout"}}, code: "timeout"},
		"reason in hint":  {offer: b.Node{Attrs: b.Attrs{"is_call_ended": "1"}, Content: hint}, code: "rejected_elsewhere"},
		"hint goes first": {offer: b.Node{Attrs: b.Attrs{"terminate_reason": "timeout"}, Content: hint}, code: "rejected_elsewhere"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newPluginCall(whatsmeow.NewClient(&store.Device{LID: self}, nil), "A", peer, peer, peer)
			t.Cleanup(c.Abort)
			p := newFakeProcess()
			c.proc = p
			v := &VoiceCalls{direct: true, current: &voiceSession{call: c}}
			tc.offer.Tag = "offer"
			v.offer(nil, &events.CallOffer{BasicCallMeta: types.BasicCallMeta{From: peer, CallCreator: peer, CallID: "A"}, Data: &tc.offer})
			if tc.live {
				require.Empty(t, p.sent)
				return
			}
			part := (<-p.sent).Part
			require.Equal(t, "offer", part.Tag)
			require.Equal(t, "1", part.Attrs["is_call_ended"])
			require.Equal(t, tc.code, part.Attrs["terminate_reason"])
			c.record(wire.Message{Op: "ended"}) // worker v0.2.0 names no reason
			require.Equal(t, wire.ReasonPeerEnded, c.Details().EndReason)
			require.Equal(t, tc.code, c.Details().EndCode)
		})
	}
}
