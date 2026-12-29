package whatsapp

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	b "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// voiceProcess is the running worker of one call, a *voip.Process.
type voiceProcess interface {
	Send(wire.Message) error
	Events() <-chan wire.Message
	Close()
	Crashed()
}

// pluginCall is bound to the exact client captured at admission. No worker
// command can select another client, start a second call or access its store.
type pluginCall struct {
	id                               string
	self, peer, from, creator, alias types.JID
	devices                          []types.JID
	envelope                         b.Node
	privacy, identity                []byte
	send                             func(context.Context, b.Node) error
	nextID                           func() string
	issueToken                       func()
	ctx                              context.Context
	cancel                           context.CancelFunc

	command   sync.Mutex
	reply     chan struct{}
	mu        sync.Mutex
	proc      voiceProcess
	request   string
	seen      bool
	sent      map[string]string // stanza ID to action, for ACKs that omit the type
	targets   []types.JID
	accepted  bool // peer acceptance or a confirmed local answer
	end       func()
	accept    func()
	sink      voiceSink
	source    voiceSource
	video     bool
	videoSink func([]byte, int)
	keyframe  func()

	details          domainCall.CallDetails
	receivedMedia    bool   // a valid speaker or video frame after acceptance
	rejectPending    bool   // a reject write may have reached WhatsApp before the worker replied
	cause, causeCode string // last event that makes a worker end the call
}

func newPluginCall(wa *whatsmeow.Client, id string, peer, from, creator types.JID) *pluginCall {
	ctx, cancel := context.WithCancel(context.Background())
	return &pluginCall{id: id, self: wa.Store.GetLID(), peer: peer, from: from, creator: creator,
		nextID: wa.GenerateMessageID, send: wa.DangerousInternals().SendNode, ctx: ctx, cancel: cancel,
		reply: make(chan struct{}, 1), sent: make(map[string]string)}
}

func (c *pluginCall) ID() string { return c.id }

func (c *pluginCall) Peer() types.JID { return c.peer }

func (c *pluginCall) Ended() bool { return c.ctx.Err() != nil }

func (c *pluginCall) OnEnd(fn func()) { c.mu.Lock(); c.end = fn; c.mu.Unlock() }

func (c *pluginCall) OnPeerAccept(fn func()) {
	c.mu.Lock()
	if !c.accepted {
		c.accept = fn
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	fn()
}

func (c *pluginCall) Receive(s voiceSink) { c.mu.Lock(); c.sink = s; c.mu.Unlock() }

func (c *pluginCall) Play(s voiceSource) { c.mu.Lock(); c.source = s; c.mu.Unlock() }

func (c *pluginCall) Abort() { c.abort("") }

func (c *pluginCall) fail() { c.abort(endWorkerFailed) }

func (c *pluginCall) abort(fallback string) {
	c.mu.Lock()
	if c.Ended() {
		c.mu.Unlock()
		return
	}
	if c.details.EndReason == "" {
		c.details.EndReason = fallback
	}
	c.cancel()
	if c.proc != nil {
		c.proc.Close()
	}
	fn := c.end
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (c *pluginCall) Details() domainCall.CallDetails {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.details
}

// because keeps the first reason given while the call was still running.
func (c *pluginCall) because(reason, code string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.Ended() && c.details.EndReason == "" {
		c.details.EndReason, c.details.EndCode = reason, plainCode(code)
	}
}

// record commits an ended message's reason and counters together. Abort
// publishes the result once, so a late worker reply cannot revise it.
func (c *pluginCall) record(m wire.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Ended() || c.details.EndReason != "" {
		return
	}
	if m.Stats != nil {
		media := domainCall.MediaStats(*m.Stats)
		media.Codec, media.DecodeError = plainCode(media.Codec), plainCode(media.DecodeError)
		c.details.Media = &media
	}
	if m.Op != "ended" {
		return
	}
	reason, code := m.Reason, m.Code
	switch reason {
	case wire.ReasonPeerEnded, wire.ReasonDeclined, wire.ReasonServerError, wire.ReasonRelayRefused,
		wire.ReasonRelayTimeout, wire.ReasonMediaLost, wire.ReasonUnsupportedMedia:
	case "":
		// Workers through v0.2.0 omit the reason. An answer confirms
		// signaling, but the relay may still fail before the first frame.
		reason = c.cause
		if reason == "" && c.accepted {
			reason = endNoMedia
			if c.receivedMedia {
				reason = wire.ReasonMediaLost
			}
		}
	default:
		reason = endUnknown
	}
	if code == "" && reason == c.cause {
		code = c.causeCode
	}
	c.details.EndReason, c.details.EndCode = cmp.Or(reason, endUnknown), plainCode(code)
}

// finalEvent names the reason if a worker ends its call on this event.
func (c *pluginCall) finalEvent(n *b.Node) (reason, code string) {
	a := n.AttrGetter()
	switch n.Tag {
	case "terminate":
		return wire.ReasonPeerEnded, a.OptionalString("reason")
	case "offer": // Ended offers only stop an incoming call that is still ringing.
		if c.creator != c.self && !c.accepted {
			return wire.ReasonPeerEnded, a.OptionalString("terminate_reason")
		}
	case "reject":
		// Busy and enc speak for one device while the others keep ringing.
		code = a.OptionalString("reason")
		if c.creator == c.self && code != "busy" && code != "enc" {
			return wire.ReasonDeclined, code
		}
	case "ack":
		code = a.OptionalString("error")
		typ := a.OptionalString("type")
		// Without an error child whatsmeow returns the ACK itself.
		child, ok := n.GetOptionalChildByTag("error")
		if code != "" && code != "0" && (typ == "offer" || typ == "" && ok && child.Attrs["call-id"] == c.id) {
			return wire.ReasonServerError, code
		}
	}
	return "", ""
}

// plainCode bounds text chosen by the network before it is logged or returned.
func plainCode(code string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9', r == '_', r == '-', r == '.':
			return r
		}
		return -1
	}, code[:min(len(code), 64)])
}

func (c *pluginCall) start(ctx context.Context, direction string, key []byte, n *b.Node) error {
	if c.self.IsEmpty() || c.Ended() {
		return errVoiceScope
	}
	p, err := voip.Open(ctx)
	if err != nil {
		c.fail()
		return err
	}
	c.mu.Lock()
	if c.Ended() {
		c.mu.Unlock()
		p.Close()
		return errVoiceScope
	}
	if c.video && !p.SupportsVideo() {
		c.mu.Unlock()
		p.Close()
		c.fail()
		return errVoiceScope
	}
	c.proc = p
	c.mu.Unlock()
	go c.read(p)
	m := wire.Message{Op: direction, ID: c.id, Self: c.self.String(), Peer: c.peer.String(), From: c.from.String(), Key: key, Video: c.video}
	for _, dev := range c.devices {
		m.Devices = append(m.Devices, dev.String())
	}
	if n != nil {
		part := callPart(n)
		m.Part = &part
	}
	return c.control(ctx, m)
}

func (c *pluginCall) Answer() error { return c.control(c.ctx, wire.Message{Op: "answer", ID: c.id}) }

func (c *pluginCall) Reject() error {
	defer c.Abort()
	return c.control(c.ctx, wire.Message{Op: "reject", ID: c.id})
}

func (c *pluginCall) Hangup() error {
	defer c.Abort()
	c.mu.Lock()
	p := c.proc
	c.mu.Unlock()
	if p != nil {
		// The worker answers in order, so its last counters arrive before the ok.
		_ = p.Send(wire.Message{Op: "ping"})
	}
	return c.control(c.ctx, wire.Message{Op: "hangup", ID: c.id})
}

func (c *pluginCall) control(ctx context.Context, m wire.Message) error {
	c.command.Lock()
	defer c.command.Unlock()
	c.mu.Lock()
	p := c.proc
	c.request, c.seen = m.Op, false
	c.mu.Unlock()
	if p == nil || c.Ended() {
		return errVoiceScope
	}
	if err := p.Send(m); err != nil {
		c.fail()
		return err
	}
	timedOut := false
	select {
	case <-c.reply:
		return nil
	case <-ctx.Done():
	case <-c.ctx.Done():
	case <-time.After(5 * time.Second):
		c.fail()
		if m.Op != "reject" {
			return errVoiceScope
		}
		timedOut = true
	}
	// The reader can process "ok" and "ended" before this goroutine runs.
	// Cancellation must not turn an acknowledged command into an HTTP 500.
	select {
	case <-c.reply:
		return nil
	default:
	}
	c.Abort()
	if m.Op == "reject" {
		c.mu.Lock()
		defer c.mu.Unlock()
		if timedOut || c.rejectPending {
			return context.DeadlineExceeded
		}
	}
	return errVoiceScope
}

func (c *pluginCall) contains(j types.JID) bool {
	bare := j.ToNonAD()
	return !j.IsEmpty() && (bare == c.peer.ToNonAD() || bare == c.from.ToNonAD() || bare == c.alias.ToNonAD())
}

func (c *pluginCall) forwardACK(n b.Node) {
	id := n.AttrGetter().OptionalString("id")
	c.mu.Lock()
	tag := c.sent[id]
	c.mu.Unlock()
	known := tag != ""
	// A matching stanza ID cannot override an explicit ID for another call.
	var consistent func(*b.Node) bool
	consistent = func(node *b.Node) bool {
		if callID := node.AttrGetter().OptionalString("call-id"); callID != "" {
			if callID != c.id {
				return false
			}
			known = true
		}
		for _, child := range node.GetChildren() {
			if !consistent(&child) {
				return false
			}
		}
		return true
	}
	if !consistent(&n) || !known {
		return
	}
	if tag != "" && n.AttrGetter().OptionalString("type") == "" {
		// The original node still goes to whatsmeow.
		n.Attrs = maps.Clone(n.Attrs)
		n.Attrs["type"] = tag
	}
	c.event(types.EmptyJID, &n)
}

// sender renames a device that signals under its phone number to the LID the
// worker knows it by. Dismissing its siblings and the media keys depend on it.
// An offer that itself came from the phone number keeps that address.
func (c *pluginCall) sender(from types.JID) types.JID {
	if c.peer.Server == types.HiddenUserServer && c.from.Server == types.HiddenUserServer &&
		from.Server == types.DefaultUserServer && from.ToNonAD() == c.alias.ToNonAD() {
		from.User, from.Server = c.peer.User, c.peer.Server
	}
	return from
}

func (c *pluginCall) event(from types.JID, n *b.Node) {
	from = c.sender(from)
	c.mu.Lock()
	if c.contains(from) && !slices.Contains(c.targets, from) && len(c.targets) < 64 {
		c.targets = append(c.targets, from)
	}
	reason, code := c.finalEvent(n)
	if reason != "" {
		c.cause, c.causeCode = reason, code
	}
	p := c.proc
	c.mu.Unlock()
	if p == nil || c.Ended() {
		return
	}
	part := callPart(n)
	// Workers through v0.2.0 read the call ID only from the error child
	// and treat any nonempty error, even "0", as a refusal.
	if reason == wire.ReasonServerError {
		part.Children = []wire.Part{{Tag: "error", Attrs: map[string]string{"call-id": c.id}}}
	} else if part.Tag == "ack" && part.Attrs["error"] == "0" {
		delete(part.Attrs, "error")
	}
	if p.Send(wire.Message{Op: "event", ID: c.id, From: from.String(), Part: &part}) != nil {
		c.fail()
	}
}

func (c *pluginCall) read(p voiceProcess) {
	defer c.fail()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	pending := false
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			if pending || p.Send(wire.Message{Op: "ping"}) != nil {
				p.Crashed()
				return
			}
			pending = true
		case m, ok := <-p.Events():
			if !ok {
				if !c.Ended() {
					p.Crashed()
				}
				return
			}
			if m.Op == "pong" {
				pending = false
				c.record(m)
				continue
			}
			if m.ID != c.id || c.Ended() {
				return
			}
			switch m.Op {
			case "signal":
				if err := c.signal(m); err != nil {
					return
				}
			case "ok":
				c.mu.Lock()
				seen := c.seen && c.request != ""
				if seen && c.request == "answer" {
					// An "ended" can follow before the caller attaches audio.
					c.accepted = true
				}
				c.request = ""
				c.mu.Unlock()
				if !seen {
					return
				}
				select {
				case c.reply <- struct{}{}:
				default:
					return
				}
			case "accepted":
				c.mu.Lock()
				fn := c.accept
				c.accept, c.accepted = nil, true
				c.mu.Unlock()
				if fn != nil {
					fn()
				}
			case "ended":
				c.record(m)
				return
			case "pull":
				c.mu.Lock()
				src := c.source
				c.mu.Unlock()
				pcm := make([]byte, wire.FrameBytes)
				if src != nil {
					frame, _ := src.ReadFrame()
					for i, x := range frame[:min(len(frame), voiceSamples)] {
						binary.LittleEndian.PutUint16(pcm[2*i:], pcm16(x))
					}
				}
				if p.Send(wire.Message{Op: "pcm", ID: c.id, PCM: pcm}) != nil {
					return
				}
			case "video", "keyframe":
				if !c.video || (m.Op == "video" && !wire.ValidVideo(m.Frame, m.Orientation)) {
					return
				}
				c.mu.Lock()
				if c.accepted && m.Op == "video" {
					c.receivedMedia = true
				}
				sink, keyframe := c.videoSink, c.keyframe
				c.mu.Unlock()
				if m.Op == "video" && sink != nil {
					sink(m.Frame, m.Orientation)
				}
				if m.Op == "keyframe" && keyframe != nil {
					keyframe()
				}
			case "speaker":
				if len(m.PCM) != wire.FrameBytes {
					return
				}
				c.mu.Lock()
				if c.accepted {
					c.receivedMedia = true
				}
				sink := c.sink
				c.mu.Unlock()
				if sink != nil {
					sink(decodeCallPCM(m.PCM))
				}
			default:
				return
			}
		}
	}
}

// Reconstruct the outer stanza from host-owned identifiers and accept only
// direct voice actions. A worker cannot answer without the matching command.
func (c *pluginCall) signal(m wire.Message) error {
	if m.ID != c.id || m.Part == nil {
		return errVoiceScope
	}
	to, err := types.ParseJID(m.To)
	if err != nil || !c.contains(to) {
		return errVoiceScope
	}
	node, err := c.wrapSignal(to, m.Part)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.ctx, 3*time.Second)
	defer cancel()
	if err = c.send(ctx, *node); err != nil {
		// A canceled whatsmeow socket write may still finish.
		if m.Part.Tag == "reject" && ctx.Err() == nil {
			c.mu.Lock()
			c.rejectPending = false
			c.mu.Unlock()
		}
		if !c.Ended() {
			logrus.WithError(err).Warn("Could not send voice call signaling")
			c.because(endSignalingFailed, "")
		}
		return err
	}
	if m.Part.Tag == "offer" && c.issueToken != nil {
		// Not tied to the ACK: an offer refused with error 463 needs the token most,
		// because it lowers that risk on the next call.
		c.issueToken()
	}
	return nil
}

func (c *pluginCall) wrapSignal(to types.JID, part *wire.Part) (*b.Node, error) {
	tag := part.Tag
	c.mu.Lock()
	defer c.mu.Unlock()
	if to != c.from && to != c.peer && !slices.Contains(c.devices, to) && !slices.Contains(c.targets, to) {
		return nil, errVoiceScope
	}
	switch tag {
	case "offer", "preaccept", "accept", "reject":
		expected := map[string]string{"offer": "outgoing", "preaccept": "incoming", "accept": "answer", "reject": "reject"}
		if c.request != expected[tag] || c.seen || to != c.from {
			return nil, errVoiceScope
		}
		c.seen = true
	case "terminate":
		if c.request == "hangup" {
			c.seen = true
		}
	case "mute_v2", "transport", "relaylatency":
	default:
		return nil, errVoiceScope
	}
	child, err := c.action(*part)
	if err != nil {
		return nil, err
	}
	child.Attrs["call-id"] = c.id
	child.Attrs["call-creator"] = c.creator
	id := c.nextID()
	if len(c.sent) >= 128 {
		clear(c.sent)
	}
	c.sent[id] = tag
	if tag == "reject" {
		c.rejectPending = true
	}
	node := b.Node{Tag: "call", Attrs: b.Attrs{"id": id, "to": to}, Content: []b.Node{child}}
	return &node, nil
}

func (c *pluginCall) action(part wire.Part) (b.Node, error) {
	action := b.Node{Tag: part.Tag, Attrs: b.Attrs{}}
	for k, v := range part.Attrs {
		switch k {
		case "reason", "count", "mute-state", "p2p-cand-round", "transport-message-type":
			action.Attrs[k] = v
		default:
			return b.Node{}, errVoiceScope
		}
	}
	var children []b.Node
	if part.Tag == "offer" && len(c.privacy) > 0 {
		children = append(children, b.Node{Tag: "privacy", Content: c.privacy})
	}
	seenVideo := false
	for _, p := range part.Children {
		if p.Tag == "video" {
			if !c.video || seenVideo || !validVideoSignal(part.Tag, p) {
				return b.Node{}, errVoiceScope
			}
			seenVideo = true
			attrs := b.Attrs{}
			for k, v := range p.Attrs {
				attrs[k] = v
			}
			children = append(children, b.Node{Tag: "video", Attrs: attrs})
			continue
		}
		attr := b.Attrs{}
		for k, v := range p.Attrs {
			switch k {
			case "medium", "protocol", "rate", "enc", "ver", "keygen", "peer_abtest_bucket_id_list", "relay_name", "latency", "xlatency", "priority":
				attr[k] = v
			default:
				return b.Node{}, errVoiceScope
			}
		}
		node := b.Node{Tag: p.Tag, Attrs: attr}
		if len(p.Data) > 0 {
			node.Content = p.Data
		}
		if p.Tag != "destination" && len(p.Children) != 0 {
			return b.Node{}, errVoiceScope
		}
		switch p.Tag {
		case "audio", "net", "capability", "te", "metadata":
		case "encopt":
			if part.Tag == "offer" {
				if c.envelope.Tag == "" {
					return b.Node{}, errors.New("missing encrypted call key")
				}
				children = append(children, c.envelope)
			}
		case "destination":
			if part.Tag != "relaylatency" {
				return b.Node{}, errVoiceScope
			}
			var dest []b.Node
			for _, target := range p.Children {
				j, err := types.ParseJID(target.Attrs["jid"])
				if err != nil || target.Tag != "to" || !c.contains(j) || !slices.Contains(c.devices, j) {
					return b.Node{}, errVoiceScope
				}
				dest = append(dest, b.Node{Tag: "to", Attrs: b.Attrs{"jid": j}})
			}
			node.Content = dest
		default:
			return b.Node{}, errVoiceScope
		}
		children = append(children, node)
	}
	if c.video && !seenVideo && (part.Tag == "offer" || part.Tag == "preaccept" || part.Tag == "accept") {
		return b.Node{}, errVoiceScope
	}
	if part.Tag == "offer" && len(c.identity) > 0 {
		children = append(children, b.Node{Tag: "device-identity", Content: c.identity})
	}
	if len(children) > 0 {
		action.Content = children
	}
	return action, nil
}
