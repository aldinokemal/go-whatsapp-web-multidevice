package whatsapp

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	b "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// fakeProcess stands in for a worker and keeps what the host sent to it.
type fakeProcess struct {
	sent   chan wire.Message
	events chan wire.Message
}

func (p *fakeProcess) Send(m wire.Message) error   { p.sent <- m; return nil }
func (p *fakeProcess) Events() <-chan wire.Message { return p.events }
func (p *fakeProcess) Close()                      {}

func newFakeProcess() *fakeProcess {
	return &fakeProcess{sent: make(chan wire.Message, 32), events: make(chan wire.Message, 32)}
}

func TestVoiceSenderUsesCallAddressing(t *testing.T) {
	self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
	phone := types.NewJID("15550000002", types.DefaultUserServer)
	device := func(jid types.JID, id uint16) types.JID { jid.Device = id; return jid }
	forward := func(c *pluginCall, tag string, from types.JID) *fakeProcess {
		t.Cleanup(c.Abort)
		p := newFakeProcess()
		c.proc, c.alias = p, phone
		v := &VoiceCalls{direct: true, current: &voiceSession{call: c}}
		v.forward(types.BasicCallMeta{From: from, CallID: "A"}, &b.Node{Tag: tag})
		return p
	}
	wa := whatsmeow.NewClient(&store.Device{LID: self}, nil)
	for _, tag := range []string{"accept", "preaccept", "reject", "terminate", "relaylatency", "transport"} {
		for _, from := range []types.JID{device(phone, 3), device(peer, 3)} {
			c := newPluginCall(wa, "A", peer, peer, self)
			p := forward(c, tag, from)
			require.Equal(t, "2:3@lid", (<-p.sent).From, tag)
			// The worker answers the address it was given.
			_, err := c.wrapSignal(device(peer, 3), &wire.Part{Tag: "transport"})
			require.NoError(t, err)
			_, err = c.wrapSignal(device(peer, 4), &wire.Part{Tag: "transport"})
			require.Error(t, err)
		}
	}
	// A caller that rang us under the phone number keeps that address.
	incoming := newPluginCall(wa, "A", peer, phone, peer)
	require.Equal(t, device(phone, 3).String(), (<-forward(incoming, "transport", device(phone, 3)).sent).From)
	other := newPluginCall(wa, "A", peer, peer, self)
	require.Empty(t, forward(other, "accept", types.NewJID("15550000009", types.DefaultUserServer)).sent)
}

func TestPluginCallBoundaries(t *testing.T) {
	self := types.NewJID("1", "lid")
	peer := types.NewJID("2", "lid")
	c := newPluginCall(whatsmeow.NewClient(&store.Device{LID: self}, nil), "A", peer, peer, self)
	t.Cleanup(c.Abort)
	c.send = func(context.Context, b.Node) error { t.Fatal("unexpected send"); return nil }
	for _, test := range []wire.Message{
		{To: "3@lid", Part: &wire.Part{Tag: "terminate"}},
		{To: "2:9@lid", Part: &wire.Part{Tag: "terminate"}},
		{To: "2@lid", Part: &wire.Part{Tag: "accept"}},
		{To: "2@lid", Part: &wire.Part{Tag: "offer"}},
		{To: "2@lid", Part: &wire.Part{Tag: "message"}},
		{To: "2@lid", Part: &wire.Part{Tag: "transport", Children: []wire.Part{{Tag: "enc"}}}},
	} {
		test.ID = "A"
		require.Error(t, c.signal(test))
	}
	p := callPart(&b.Node{Tag: "offer", Attrs: b.Attrs{"caller_pn": "private"}, Content: []b.Node{
		{Tag: "privacy", Content: []byte("private")}, {Tag: "device-identity"}, {Tag: "enc"},
		{Tag: "relay", Content: []b.Node{{Tag: "token", Content: []byte("relay")}}},
	}})
	require.Empty(t, p.Attrs)
	require.Len(t, p.Children, 1)
	require.Equal(t, []byte("relay"), p.Children[0].Children[0].Data)
	require.False(t, observeCalls(nil, func(*b.Node) {}))
}

// Optional integration test uses the real signed executable and a fake host.
// There is no pairing, relay endpoint or connection to WhatsApp.
func TestSignedVoiceWorker(t *testing.T) {
	path := os.Getenv("GOWA_TEST_VOIP")
	if path == "" {
		t.Skip("set GOWA_TEST_VOIP to an offline signed executable")
	}
	voip.Start(t.Context(), t.TempDir(), path)
	require.Eventually(t, voip.Available, 8*time.Second, 10*time.Millisecond)
	self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
	startCall := func(incoming, video bool) (*pluginCall, chan b.Node) {
		c := newPluginCall(whatsmeow.NewClient(&store.Device{LID: self}, nil), "A", peer, peer, self)
		t.Cleanup(c.Abort)
		c.video = video
		signals := make(chan b.Node, 8)
		c.send = func(_ context.Context, n b.Node) error { signals <- n; return nil }
		var err error
		if incoming {
			c.creator = peer
			offer := &b.Node{Tag: "offer"}
			if video {
				offer.Content = []b.Node{{Tag: "video", Attrs: b.Attrs{"enc": "h.264", "dec": "H264"}}}
			}
			err = c.start(t.Context(), "incoming", make([]byte, 32), offer)
		} else {
			c.envelope = b.Node{Tag: "enc", Content: []byte("ciphertext")}
			c.privacy = []byte("opaque")
			c.identity = []byte("identity")
			err = c.start(t.Context(), "outgoing", make([]byte, 32), nil)
		}
		require.NoError(t, err)
		return c, signals
	}
	next := func(ch chan b.Node, tag string) b.Node {
		select {
		case n := <-ch:
			require.Equal(t, "call", n.Tag)
			require.Equal(t, peer, n.Attrs["to"])
			require.NotEmpty(t, n.Attrs["id"])
			action := n.GetChildByTag(tag)
			require.Equal(t, "A", action.Attrs["call-id"])
			return action
		case <-time.After(3 * time.Second):
			t.Fatalf("missing %s", tag)
			return b.Node{}
		}
	}
	if voip.VideoAvailable() {
		outgoing, sent := startCall(false, true)
		offer := next(sent, "offer")
		require.Equal(t, "h.264", offer.GetChildByTag("video").Attrs["enc"])
		outgoing.event(peer, &b.Node{Tag: "accept", Content: []b.Node{{Tag: "video", Attrs: b.Attrs{"dec": "H264"}}}})
		next(sent, "transport")
		require.NoError(t, outgoing.Hangup())
		next(sent, "terminate")
		incoming, received := startCall(true, true)
		pre := next(received, "preaccept")
		require.Equal(t, "H264", pre.GetChildByTag("video").Attrs["dec"])
		require.NoError(t, incoming.Answer())
		accept := next(received, "accept")
		require.Equal(t, "H264", accept.GetChildByTag("video").Attrs["dec"])
		require.NoError(t, incoming.Hangup())
		next(received, "terminate")
		t.Log("verified incoming and outgoing video signaling")
	}
	start := func(incoming bool) (*pluginCall, chan b.Node) { return startCall(incoming, false) }
	a, left := start(false)
	bcall, right := start(true)
	offer := next(left, "offer")
	var tags []string
	for _, item := range offer.GetChildren() {
		tags = append(tags, item.Tag)
	}
	require.Equal(t, []string{"privacy", "audio", "audio", "net", "capability", "enc", "encopt", "device-identity"}, tags)
	next(right, "preaccept")
	require.NoError(t, bcall.Reject())
	next(right, "reject")
	require.False(t, a.Ended())
	accepted := make(chan struct{})
	a.OnPeerAccept(func() { close(accepted) })
	a.event(peer, &b.Node{Tag: "accept"})
	next(left, "transport")
	select {
	case <-accepted:
	default:
		t.Fatal("missing acceptance")
	}
	require.NoError(t, a.Hangup())
	next(left, "terminate")
	c, ch := start(true)
	next(ch, "preaccept")
	require.NoError(t, c.Answer())
	next(ch, "accept")
	c.event(peer, &b.Node{Tag: "terminate"})
	require.Eventually(t, c.Ended, time.Second, 10*time.Millisecond)
	d, _ := start(true)
	d.event(peer, &b.Node{Tag: "offer", Attrs: b.Attrs{"terminate_reason": "accepted_elsewhere"}})
	require.Eventually(t, d.Ended, time.Second, 10*time.Millisecond)
	// After acceptance an unusable allocation must still end the call.
	lost, signals := start(false)
	next(signals, "offer")
	lost.event(peer, &b.Node{Tag: "accept"})
	next(signals, "transport")
	lost.event(peer, &b.Node{Tag: "transport", Content: []b.Node{{Tag: "relay"}}})
	next(signals, "terminate")
	require.Eventually(t, lost.Ended, time.Second, 10*time.Millisecond)
	e, _ := start(false)
	// A command for another call is a protocol violation. The worker exits
	// and GOWA must clean up, probe once and never replay the call.
	require.NoError(t, e.proc.Send(wire.Message{Op: "answer", ID: "other"}))
	require.Eventually(t, e.Ended, 2*time.Second, 10*time.Millisecond)
	require.Eventually(t, voip.Available, 9*time.Second, 100*time.Millisecond)
}
