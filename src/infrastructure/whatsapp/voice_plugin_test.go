package whatsapp

import (
	"context"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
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
func (p *fakeProcess) Crashed()                    {}

func newFakeProcess() *fakeProcess {
	return &fakeProcess{sent: make(chan wire.Message, 32), events: make(chan wire.Message, 32)}
}

// Deliver both messages before the control goroutine resumes after Send.
type immediateEndProcess struct {
	*fakeProcess
	call *pluginCall
}

func (p immediateEndProcess) Send(m wire.Message) error {
	p.events <- wire.Message{Op: "signal", ID: m.ID, To: "2@lid", Part: &wire.Part{Tag: "accept"}}
	p.events <- wire.Message{Op: "ok", ID: m.ID}
	p.events <- wire.Message{Op: "ended", ID: m.ID} // v0.2.0 omits the reason
	p.call.read(p)
	return nil
}

func TestPluginAnswerConfirmedBeforeImmediateEnd(t *testing.T) {
	self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
	wa := whatsmeow.NewClient(&store.Device{LID: self}, nil)
	for range 20 {
		c := newPluginCall(wa, "A", peer, peer, peer)
		c.proc = immediateEndProcess{newFakeProcess(), c}
		c.send = func(context.Context, b.Node) error { return nil }
		require.NoError(t, c.Answer())
		require.Equal(t, endNoMedia, c.Details().EndReason)
	}
}

// The end callback publishes one immutable snapshot, even if the worker is
// still flushing its last message when a control command times out.
func TestPluginEndAtControlTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
		wa := whatsmeow.NewClient(&store.Device{LID: self}, nil)
		end := wire.Message{Op: "ended", ID: "A", Reason: wire.ReasonRelayRefused, Code: "452", Stats: &wire.Stats{RelayPort: 3480}}
		const deadline = 5 * time.Second
		for _, delay := range []time.Duration{deadline - time.Nanosecond, deadline, deadline + time.Nanosecond} {
			c := newPluginCall(wa, "A", peer, peer, peer)
			p := newFakeProcess()
			c.proc = p
			var published domainCall.CallDetails
			c.OnEnd(func() { published = c.Details() })
			go c.read(p)
			timer := time.AfterFunc(delay, func() { p.events <- end })
			require.Error(t, c.Answer())
			synctest.Wait()
			timer.Stop()
			// At the deadline either side may win, but its whole result wins.
			if published.EndReason == wire.ReasonRelayRefused {
				require.LessOrEqual(t, delay, deadline)
				require.Equal(t, "452", published.EndCode)
				require.NotNil(t, published.Media)
				require.Equal(t, 3480, published.Media.RelayPort)
			} else {
				require.GreaterOrEqual(t, delay, deadline)
				require.Equal(t, endWorkerFailed, published.EndReason)
				require.Empty(t, published.EndCode)
				require.Nil(t, published.Media)
				c.record(end) // a frame that already passed the reader's cancellation check
				c.record(wire.Message{Op: "pong", Stats: end.Stats})
			}
			require.Equal(t, published, c.Details())
		}
	})
}

func TestVoiceControlTimeoutKeepsFirstCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
		wa := whatsmeow.NewClient(&store.Device{LID: self}, nil)
		for action, want := range map[string]string{"answer": endWorkerFailed, "reject": endLocalReject, "hangup": endLocalHangup} {
			c := newPluginCall(wa, "A", peer, peer, peer)
			c.proc = newFakeProcess() // no command reply
			v := &VoiceCalls{direct: true}
			v.incoming(c, peer.String())
			if action == "hangup" {
				v.accepted(v.current, false)
			}
			_, err := v.control(domainCall.AnswerCallRequest{CallID: c.id}, action)
			require.Error(t, err)
			if action == "reject" {
				require.ErrorIs(t, err, context.DeadlineExceeded)
			} else {
				require.NotErrorIs(t, err, context.DeadlineExceeded)
			}
			require.Equal(t, endWorkerFailed, c.Details().EndReason)
			status, err := v.StatusDetails()
			require.NoError(t, err)
			require.Equal(t, "ended", status.State)
			require.Equal(t, &domainCall.CallDetails{EndReason: want}, status.Details, action)
		}
	})
}

func TestRejectWithoutWorkerConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		send    func(context.Context, b.Node) error
		unknown bool
	}{
		{"send failed", func(context.Context, b.Node) error { return errVoiceScope }, false},
		{"send timed out", func(ctx context.Context, _ b.Node) error { <-ctx.Done(); return ctx.Err() }, true},
		{"worker exited after send", func(context.Context, b.Node) error { return nil }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := types.NewJID("2", "lid")
				wa := whatsmeow.NewClient(&store.Device{LID: types.NewJID("1", "lid")}, nil)
				c := newPluginCall(wa, "A", peer, peer, peer)
				p := newFakeProcess()
				c.proc, c.send = p, tc.send
				v := &VoiceCalls{direct: true}
				v.incoming(c, peer.String())
				go c.read(p)
				go func() {
					<-p.sent
					p.events <- wire.Message{Op: "signal", ID: c.id, To: peer.String(), Part: &wire.Part{Tag: "reject"}}
					close(p.events)
				}()
				handled, err := v.RejectIfManaged(t.Context(), wa, peer, c.id)
				require.True(t, handled)
				require.Error(t, err)
				if tc.unknown {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				} else {
					require.NotErrorIs(t, err, context.DeadlineExceeded)
				}
			})
		})
	}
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

func TestVoiceOfferACKScope(t *testing.T) {
	self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
	c := newPluginCall(whatsmeow.NewClient(&store.Device{LID: self}, nil), "A", peer, peer, self)
	t.Cleanup(c.Abort)
	p := newFakeProcess()
	c.proc, c.sent["offer-id"] = p, "offer"
	v := &VoiceCalls{direct: true, current: &voiceSession{call: c}}
	ack := &b.Node{Tag: "ack", Attrs: b.Attrs{"id": "offer-id", "type": "offer", "error": "463", "call-id": "B"}}
	v.rawCall(ack)
	delete(ack.Attrs, "call-id")
	ack.Content = []b.Node{{Tag: "error", Attrs: b.Attrs{"call-id": "B"}}}
	v.rawCall(ack)
	require.Empty(t, p.sent)

	// A transport failure is not a refused offer, even when it names this call.
	transport, err := c.wrapSignal(peer, &wire.Part{Tag: "transport"})
	require.NoError(t, err)
	untyped := &b.Node{Tag: "ack", Attrs: b.Attrs{"id": transport.Attrs["id"], "error": "500"},
		Content: []b.Node{{Tag: "error", Attrs: b.Attrs{"call-id": "A"}}}}
	v.rawCall(untyped)
	require.Len(t, p.sent, 1)
	require.Equal(t, "transport", (<-p.sent).Part.Attrs["type"])
	require.NotContains(t, untyped.Attrs, "type")
	require.Empty(t, c.cause)

	// Nor is an error for a stanza the call no longer remembers, when the ACK
	// names the call itself and has no error child.
	v.rawCall(&b.Node{Tag: "ack", Attrs: b.Attrs{"id": "forgotten", "error": "500", "call-id": "A"}})
	require.Len(t, p.sent, 1)
	require.Empty(t, (<-p.sent).Part.Children)
	require.Empty(t, c.cause)

	ack.Content = nil
	delete(ack.Attrs, "type")
	v.rawCall(ack)
	require.Len(t, p.sent, 1)
	part := (<-p.sent).Part
	require.Equal(t, "offer", part.Attrs["type"])
	require.Equal(t, []wire.Part{{Tag: "error", Attrs: map[string]string{"call-id": "A"}}}, part.Children)
	require.Equal(t, wire.ReasonServerError, c.cause)
	require.Nil(t, ack.Content, "leave the original whatsmeow node alone")

	ack.Attrs["error"] = "0"
	v.rawCall(ack)
	require.Len(t, p.sent, 1)
	require.NotContains(t, (<-p.sent).Part.Attrs, "error")
}

func TestPluginCallEndReasons(t *testing.T) {
	self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
	stats := &wire.Stats{RelayPort: 3478, Codec: "opus", PacketsSent: 9}
	audio := wire.Message{Op: "speaker", ID: "A", PCM: make([]byte, wire.FrameBytes)}
	video := wire.Message{Op: "video", ID: "A", Frame: []byte{0, 0, 1, 0x65, 1}}
	ended := wire.Message{Op: "ended", ID: "A"}
	node := func(tag string, attrs b.Attrs) *b.Node { return &b.Node{Tag: tag, Attrs: attrs} }
	for name, tc := range map[string]struct {
		event        *b.Node
		answered     bool
		incoming     bool
		videoCall    bool
		worker       []wire.Message // the pipe closes after these
		reason, code string
		media        bool
	}{
		"reason, code and counters": {worker: []wire.Message{{Op: "ended", ID: "A", Reason: "server_error", Code: "463", Stats: stats}}, reason: "server_error", code: "463", media: true},
		"counters from a pong":      {worker: []wire.Message{{Op: "pong", Stats: stats}, {Op: "ended", ID: "A", Reason: "media_lost"}}, reason: "media_lost", media: true},
		"code without a reason": {event: node("terminate", b.Attrs{"reason": "timeout"}),
			worker: []wire.Message{{Op: "ended", ID: "A", Code: "gone"}}, reason: "peer_ended", code: "gone"},
		"reason without a code": {event: node("ack", b.Attrs{"type": "offer", "error": "463"}),
			worker: []wire.Message{{Op: "ended", ID: "A", Reason: "server_error"}}, reason: "server_error", code: "463"},
		"unknown reason": {worker: []wire.Message{{Op: "ended", ID: "A", Reason: "from_the_future"}}, reason: "unknown"},
		"hostile code":   {worker: []wire.Message{{Op: "ended", ID: "A", Reason: "peer_ended", Code: "a\n\"b\u00e9 " + strings.Repeat("c", 100)}}, reason: "peer_ended", code: "ab" + strings.Repeat("c", 57)},
		"worker wins over the event": {event: node("terminate", b.Attrs{"reason": "timeout"}),
			worker: []wire.Message{{Op: "ended", ID: "A", Reason: "media_lost"}}, reason: "media_lost"},
		"crash":            {worker: nil, reason: "worker_failed"},
		"unknown op":       {worker: []wire.Message{{Op: "later"}}, reason: "worker_failed"},
		"another call":     {worker: []wire.Message{{Op: "ended", ID: "B"}}, reason: "worker_failed"},
		"forbidden signal": {worker: []wire.Message{{Op: "signal", ID: "A", To: "3@lid", Part: &wire.Part{Tag: "terminate"}}}, reason: "worker_failed"},
		"send failure":     {worker: []wire.Message{{Op: "signal", ID: "A", To: "2@lid", Part: &wire.Part{Tag: "terminate"}}}, reason: "signaling_failed"},
		// Worker v0.2.0 ends a call without a reason.
		"old worker, ended before audio attached": {worker: []wire.Message{{Op: "accepted", ID: "A"}, ended}, reason: "no_media"},
		"old worker, audio arrived":               {answered: true, worker: []wire.Message{audio, ended}, reason: "media_lost"},
		"old worker, only video arrived":          {answered: true, videoCall: true, worker: []wire.Message{video, ended}, reason: "media_lost"},
		"old worker, only pre-answer audio":       {worker: []wire.Message{audio, {Op: "accepted", ID: "A"}, ended}, reason: "no_media"},
		"old worker, keyframe request only":       {answered: true, videoCall: true, worker: []wire.Message{{Op: "keyframe", ID: "A"}, ended}, reason: "no_media"},
		"explicit relay failure before media":     {answered: true, worker: []wire.Message{{Op: "ended", ID: "A", Reason: wire.ReasonRelayTimeout}}, reason: "relay_timeout"},
		"old worker, peer ended":                  {event: node("terminate", b.Attrs{"reason": "timeout"}), worker: []wire.Message{{Op: "ended", ID: "A"}}, reason: "peer_ended", code: "timeout"},
		"old worker, answered elsewhere": {incoming: true, event: node("offer", b.Attrs{"terminate_reason": "accepted_elsewhere"}),
			worker: []wire.Message{{Op: "ended", ID: "A"}}, reason: "peer_ended", code: "accepted_elsewhere"},
		"old worker, declined":         {event: node("reject", nil), worker: []wire.Message{{Op: "ended", ID: "A"}}, reason: "declined"},
		"old worker, one device busy":  {event: node("reject", b.Attrs{"reason": "busy"}), answered: true, worker: []wire.Message{audio, ended}, reason: "media_lost"},
		"old worker, offer refused":    {event: node("ack", b.Attrs{"type": "offer", "error": "463"}), worker: []wire.Message{{Op: "ended", ID: "A"}}, reason: "server_error", code: "463"},
		"old worker, transport error":  {event: node("ack", b.Attrs{"type": "transport", "error": "500"}), answered: true, worker: []wire.Message{audio, ended}, reason: "media_lost"},
		"old worker, successful offer": {event: node("ack", b.Attrs{"type": "offer", "error": "0"}), answered: true, worker: []wire.Message{audio, ended}, reason: "media_lost"},
		"old worker, stale notice":     {incoming: true, event: node("offer", b.Attrs{"is_call_ended": "1", "terminate_reason": "timeout"}), answered: true, worker: []wire.Message{ended}, reason: "no_media"},
		"old worker, nothing to go on": {worker: []wire.Message{{Op: "ended", ID: "A"}}, reason: "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			creator := self
			if tc.incoming {
				creator = peer
			}
			c := newPluginCall(whatsmeow.NewClient(&store.Device{LID: self}, nil), "A", peer, peer, creator)
			p := newFakeProcess()
			c.proc = p
			c.accepted = tc.answered
			c.video = tc.videoCall
			if tc.event != nil {
				c.event(peer, tc.event)
			}
			for _, m := range tc.worker {
				p.events <- m
			}
			close(p.events)
			c.read(p)
			require.True(t, c.Ended())
			c.because("local_hangup", "")
			got := c.Details()
			require.Equal(t, tc.reason, got.EndReason)
			require.Equal(t, tc.code, got.EndCode)
			if tc.media {
				require.Equal(t, &domainCall.MediaStats{RelayPort: 3478, Codec: "opus", PacketsSent: 9}, got.Media)
			} else {
				require.Nil(t, got.Media)
			}
		})
	}
}

// Pongs arrive every ten seconds, so a hangup asks for the final counters.
func TestPluginHangupFetchesCounters(t *testing.T) {
	self, peer := types.NewJID("1", "lid"), types.NewJID("2", "lid")
	c := newPluginCall(whatsmeow.NewClient(&store.Device{LID: self}, nil), "A", peer, peer, self)
	c.send = func(context.Context, b.Node) error { return nil }
	p := newFakeProcess()
	c.proc = p
	go c.read(p)
	go func() {
		for m := range p.sent {
			if m.Op == "ping" {
				p.events <- wire.Message{Op: "pong", Stats: &wire.Stats{PacketsSent: 3, MissingAudio: 2, DecodeError: "bad_frame-50\n"}}
				continue
			}
			p.events <- wire.Message{Op: "signal", ID: "A", To: "2@lid", Part: &wire.Part{Tag: "terminate"}}
			p.events <- wire.Message{Op: "ok", ID: "A"}
			return
		}
	}()
	require.NoError(t, c.Hangup())
	require.Equal(t, &domainCall.MediaStats{PacketsSent: 3, MissingAudio: 2, DecodeError: "bad_frame-50"}, c.Details().Media)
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
		{Tag: "net", Attrs: b.Attrs{"medium": "2", "protocol": "0"}},
		{Tag: "relay", Content: []b.Node{{Tag: "token", Content: []byte("relay")}, {Tag: "te2", Attrs: b.Attrs{"protocol": "1"}}}},
	}})
	require.Empty(t, p.Attrs)
	require.Len(t, p.Children, 1)
	require.Equal(t, []byte("relay"), p.Children[0].Children[0].Data)
	// The worker dials UDP only, so it has to recognize a TCP relay entry.
	require.Equal(t, map[string]string{"protocol": "1"}, p.Children[0].Children[1].Attrs)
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
	// WhatsApp can refuse an offer with just the stanza ID. Even older
	// workers should finish immediately instead of waiting for a timeout.
	refused, sent := start(false)
	v := &VoiceCalls{direct: true, current: &voiceSession{call: refused}}
	v.rawCall(&b.Node{Tag: "ack", Attrs: b.Attrs{"id": (<-sent).Attrs["id"], "error": "463"}})
	require.Eventually(t, refused.Ended, time.Second, 10*time.Millisecond)
	require.Equal(t, wire.ReasonServerError, refused.Details().EndReason)
	require.Equal(t, "463", refused.Details().EndCode)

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
	require.Contains(t, []string{endNoMedia, wire.ReasonRelayTimeout}, lost.Details().EndReason)
	e, _ := start(false)
	// A command for another call is a protocol violation. The worker exits
	// and GOWA must clean up, probe once and never replay the call.
	require.NoError(t, e.proc.Send(wire.Message{Op: "answer", ID: "other"}))
	require.Eventually(t, e.Ended, 2*time.Second, 10*time.Millisecond)
	require.Eventually(t, voip.Available, 9*time.Second, 100*time.Millisecond)
}
