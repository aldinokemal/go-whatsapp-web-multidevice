// Signal envelope helpers adapted from Meowcaller (MIT).
// See docs/voice-adapter-license.txt for the original notice.
package whatsapp

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	b "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

var (
	errVoiceScope   = errors.New("invalid voice call scope")
	errNoCallDevice = errors.New("no callee device can receive the call key")
)

func newVoiceCalls(wa *whatsmeow.Client) *VoiceCalls {
	v := &VoiceCalls{ready: voip.Available, videoReady: voip.VideoAvailable}
	if !observeCalls(wa, v.rawCall) {
		logrus.Warn("Voice adapter incompatible with this client")
		return nil
	}
	v.dial = func(ctx context.Context, target string) (voiceCall, error) {
		// Only the host can resolve a target, create the call key or use Signal.
		jid, err := utils.ParseJID(target)
		if err != nil {
			return nil, err
		}
		peer, err := resolvePeerLID(ctx, wa, jid)
		if err != nil {
			return nil, err
		}
		devices, err := wa.GetUserDevices(ctx, []types.JID{peer})
		if err != nil {
			return nil, err
		}
		var id [16]byte
		rand.Read(id[:])
		key := make([]byte, 32)
		rand.Read(key)
		c := newPluginCall(wa, strings.ToUpper(hex.EncodeToString(id[:])), peer, peer, wa.Store.GetLID())
		c.alias = NormalizeJIDFromLID(ctx, jid, wa)
		c.issueToken = func() {
			di := wa.DangerousInternals()
			if now := time.Now(); privacyTokenDue(di.GetTCTokenSenderTS(peer), now) {
				go di.IssuePrivacyTokenAndSave(peer, now)
			}
		}
		if c.self.IsEmpty() {
			c.Abort()
			return nil, errVoiceScope
		}
		c.devices = devices
		if err = c.seal(ctx, wa, key); err != nil {
			c.Abort()
			return nil, err
		}
		v.mu.Lock()
		s := v.current
		if ctx.Err() != nil || s == nil || s.call != nil || s.cancel == nil || !v.direct || v.closed {
			v.mu.Unlock()
			c.Abort()
			return nil, errVoiceScope
		}
		c.video = s.status.Video
		s.call, s.busy = c, true
		v.mu.Unlock()
		if err = c.start(ctx, "outgoing", key, nil); err != nil {
			return nil, fmt.Errorf("start call: %w (%s)", err, cmp.Or(c.Details().EndReason, "interrupted"))
		}
		return c, nil
	}
	wa.AddEventHandler(func(event any) {
		switch ev := event.(type) {
		case *events.CallOffer:
			v.offer(wa, ev)
		case *events.CallPreAccept:
			v.forward(ev.BasicCallMeta, ev.Data)
		case *events.CallAccept:
			v.forward(ev.BasicCallMeta, ev.Data)
		case *events.CallReject:
			v.forward(ev.BasicCallMeta, ev.Data)
		case *events.CallTerminate:
			v.forward(ev.BasicCallMeta, ev.Data)
		case *events.CallRelayLatency:
			v.forward(ev.BasicCallMeta, ev.Data)
		case *events.CallTransport:
			v.forward(ev.BasicCallMeta, ev.Data)
		}
	})
	return v
}

// Only installed before Connect. The pinned client drops unmatched ACKs and
// omits the queue age from CallOffer. Always chain the original handlers.
func observeCalls(wa *whatsmeow.Client, observe func(*b.Node)) bool {
	if wa == nil || wa.IsConnected() {
		return false
	}
	field := reflect.ValueOf(wa).Elem().FieldByName("nodeHandlers")
	if !field.IsValid() || !field.CanAddr() || field.Kind() != reflect.Map || field.IsNil() ||
		field.Type().Key() != reflect.TypeOf("") || !field.Type().Elem().ConvertibleTo(reflect.TypeOf((func(context.Context, *b.Node))(nil))) {
		return false
	}
	handlers := reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem()
	if orig := handlers.MapIndex(reflect.ValueOf("call")); !orig.IsValid() || orig.IsNil() {
		return false
	}
	for _, tag := range []string{"ack", "call"} {
		key := reflect.ValueOf(tag)
		orig := handlers.MapIndex(key)
		handler := func(ctx context.Context, n *b.Node) {
			if n != nil && (n.Tag == "call" || n.AttrGetter().OptionalString("class") == "call") {
				observe(n)
			}
			if orig.IsValid() && !orig.IsNil() {
				orig.Call([]reflect.Value{reflect.ValueOf(ctx), reflect.ValueOf(n)})
			}
		}
		handlers.SetMapIndex(key, reflect.ValueOf(handler).Convert(field.Type().Elem()))
	}
	return true
}

func (v *VoiceCalls) rawCall(n *b.Node) {
	if n.Tag == "call" {
		q, _ := strconv.ParseUint(n.AttrGetter().OptionalString("e"), 10, 32)
		if q >= 30 && q < 1_000_000_000 && len(n.GetChildren()) == 1 && n.GetChildren()[0].Tag == "offer" {
			v.mu.Lock()
			v.stale = n.GetChildren()[0].AttrGetter().OptionalString("call-id")
			v.mu.Unlock()
		}
		return
	}
	c := v.worker()
	if c == nil {
		return
	}
	id := n.AttrGetter().OptionalString("id")
	if !c.matchesACK(id, n) {
		return
	}
	if a := n.AttrGetter(); a.OptionalString("type") == "offer" && a.OptionalString("error") == "" {
		c.offerAccepted()
	}
	c.event(types.EmptyJID, n)
}

func (v *VoiceCalls) worker() *pluginCall {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.current == nil || !v.direct || v.closed {
		return nil
	}
	c, _ := v.current.call.(*pluginCall)
	return c
}

func (v *VoiceCalls) forward(meta types.BasicCallMeta, n *b.Node) {
	if n == nil || !meta.GroupJID.IsEmpty() {
		return
	}
	if c := v.worker(); c != nil && c.id == meta.CallID && (c.contains(meta.From) ||
		(n.Tag == "offer" && c.contains(meta.CallCreator)) ||
		(n.Tag == "terminate" && (meta.From.IsEmpty() || meta.From.ToNonAD() == c.self.ToNonAD()))) {
		c.event(meta.From, n)
	}
}

func (v *VoiceCalls) offer(wa *whatsmeow.Client, ev *events.CallOffer) {
	if ev.Data == nil {
		return
	}
	v.mu.Lock()
	generation := v.generation
	stale := v.stale == ev.CallID
	if stale {
		v.stale = ""
	}
	v.mu.Unlock()
	if ended, reason := endedCallOffer(ev.Data); ended {
		// A worker reads these two attributes only, never the hint inside the offer.
		v.forward(ev.BasicCallMeta, &b.Node{Tag: "offer", Attrs: b.Attrs{"is_call_ended": "1", "terminate_reason": reason}})
		return
	}
	_, group := ev.Data.GetOptionalChildByTag("group_info")
	tracks := ev.Data.GetChildrenByTag("video")
	video := len(tracks) > 0
	if video && (len(tracks) != 1 || !compatibleVideoOffer(tracks[0])) {
		return
	}
	if stale || !v.allowOffer(voiceOffer{CallID: ev.CallID, Group: group || !ev.GroupJID.IsEmpty(), Video: video}) {
		return
	}
	peer := ev.CallCreator
	if peer.IsEmpty() {
		peer = ev.From
	}
	if peer.IsEmpty() || ev.From.IsEmpty() || wa.Store.GetLID().IsEmpty() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key, err := decryptInboundCallKey(ctx, wa, ev)
	if err != nil || len(key) != 32 {
		return
	}
	c := newPluginCall(wa, ev.CallID, peer, ev.From, peer)
	caller := NormalizeJIDFromLID(ctx, peer, wa).ToNonAD()
	c.alias = caller
	c.video = video
	s := v.reserveIncoming(c, caller.String(), generation, video)
	if s == nil {
		return
	}
	if err = c.start(ctx, "incoming", key, ev.Data); err != nil {
		c.Abort()
		return
	}
	v.mu.Lock()
	if v.current == s {
		s.busy = false
	}
	v.mu.Unlock()
}

// Translate only the call subtree. Exclude Signal envelopes and identity,
// privacy and address-book metadata before crossing the process boundary.
func callPart(n *b.Node) wire.Part {
	p := wire.Part{Tag: n.Tag, Attrs: map[string]string{}}
	if n.Tag == "video" {
		// No identity, network or device metadata is needed for H.264 negotiation.
		for _, k := range []string{"enc", "dec"} {
			if v, ok := n.Attrs[k].(string); ok {
				p.Attrs[k] = v
			}
		}
		return p
	}
	for _, k := range []string{"type", "reason", "error", "call-id", "is_call_ended", "terminate_reason", "id", "jid", "pid", "peer_pid", "relay_id", "relay_name", "token_id", "xtoken_id", "auth_token_id", "is_fna", "protocol", "c2r_rtt", "xlatency", "latency", "ver"} {
		switch a := n.Attrs[k].(type) {
		case string:
			p.Attrs[k] = a
		case types.JID:
			p.Attrs[k] = a.String()
		}
	}
	switch n.Tag {
	case "te", "te2", "key", "token", "voip_settings", "capability":
		switch data := n.Content.(type) {
		case []byte:
			p.Data = data
		case string:
			p.Data = []byte(data)
		}
	}
	for _, node := range n.GetChildren() {
		switch node.Tag {
		case "enc", "destination", "privacy", "device-identity", "identity", "biz", "metadata":
			continue
		}
		child := callPart(&node)
		switch node.Tag {
		case "relay", "key", "token", "te2", "te", "user", "device", "participant", "video", "voip_settings", "capability", "error", "relaylatency", "transport":
			p.Children = append(p.Children, child)
		default:
			p.Children = append(p.Children, child.Children...)
		}
	}
	return p
}

// seal encrypts the call key for every device that can receive it. c.devices
// keeps the full rung set: the server also rings a device we could not encrypt
// for, so the worker still has to dismiss it.
// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/572b55e41a36c1f435a76599c2621a4f9a13fcba/src/voip/facade.rs#L2395-L2402
func (c *pluginCall) seal(ctx context.Context, wa *whatsmeow.Client, key []byte) error {
	// Clients never establish Signal sessions with hosted (Cloud API) companions.
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/572b55e41a36c1f435a76599c2621a4f9a13fcba/src/voip/facade.rs#L1759-L1764
	c.devices = slices.DeleteFunc(c.devices, func(dev types.JID) bool {
		return dev.Device == 99 || dev.Server == types.HostedServer || dev.Server == types.HostedLIDServer
	})
	var dest []b.Node
	var identity bool
	for _, dev := range c.devices {
		ciphertext, typ, need, err := encryptCallKeyForDevice(ctx, wa, dev, key)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			logrus.Warn("Skipped a callee device without a usable Signal session")
			continue
		}
		identity = identity || need
		enc := b.Node{Tag: "enc", Attrs: b.Attrs{"v": "2", "type": typ, "count": "0"}, Content: ciphertext}
		dest = append(dest, b.Node{Tag: "to", Attrs: b.Attrs{"jid": dev}, Content: []b.Node{enc}})
	}
	switch {
	case len(dest) == 0:
		return errNoCallDevice
	case len(c.devices) == 1:
		c.envelope = dest[0].GetChildren()[0]
	default:
		// A single surviving key must stay addressed to its own device.
		// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/572b55e41a36c1f435a76599c2621a4f9a13fcba/wacore/src/stanza/call.rs#L872-L886
		c.envelope = b.Node{Tag: "destination", Content: dest}
	}
	if identity {
		data, err := proto.Marshal(wa.Store.Account)
		if err != nil {
			return err
		}
		c.identity = data
	}
	// Returns no expired token and loads the sender timestamp for issueToken.
	if token, err := wa.DangerousInternals().EnsureTCToken(ctx, c.peer); err == nil {
		c.privacy = token
	}
	return nil
}

// privacyTokenDue mirrors shouldSendNewTCToken, which whatsmeow does not export:
// a contact gets one token per seven-day bucket.
func privacyTokenDue(sent, now time.Time) bool {
	const bucket = 7 * 24 * 60 * 60
	return now.Unix()/bucket > sent.Unix()/bucket
}

// A cache miss may need one usync query before device discovery.
func resolvePeerLID(ctx context.Context, cli *whatsmeow.Client, jid types.JID) (types.JID, error) {
	if jid.Server == types.HiddenUserServer {
		return jid, nil
	}
	if lid := utils.ResolvePhoneToLID(ctx, jid, cli); !lid.IsEmpty() {
		return lid, nil
	}
	info, err := cli.GetUserInfo(ctx, []types.JID{jid})
	if err != nil {
		return types.EmptyJID, err
	}
	if lid := info[jid].LID; !lid.IsEmpty() {
		return lid, nil
	}
	if lid := utils.ResolvePhoneToLID(ctx, jid, cli); !lid.IsEmpty() {
		return lid, nil
	}
	return types.EmptyJID, errors.New("WhatsApp returned no LID for the callee")
}

// callKeyPlaintext wraps the raw callKey as the Signal message body
// Message{Call{CallKey}} (whatsmeow adds Signal padding during encryption).
func callKeyPlaintext(callKey []byte) ([]byte, error) {
	return proto.Marshal(&waE2E.Message{Call: &waE2E.Call{CallKey: callKey}})
}

// encryptCallKeyForDevice encrypts the callKey to one peer device's Signal session,
// fetching a pre-key bundle if no session exists yet. Returns the ciphertext, the enc
// type ("pkmsg" for a fresh session, "msg" for an existing one), and whether the offer
// must carry our <device-identity> (true for pkmsg).
func encryptCallKeyForDevice(ctx context.Context, cli *whatsmeow.Client, dev types.JID, callKey []byte) ([]byte, string, bool, error) {
	pt, err := callKeyPlaintext(callKey)
	if err != nil {
		return nil, "", false, err
	}
	di := cli.DangerousInternals()
	enc, needIdentity, err := di.EncryptMessageForDevice(ctx, pt, dev, nil, nil, nil)
	if err != nil {
		bundles := di.FetchPreKeysNoError(ctx, []types.JID{dev})
		enc, needIdentity, err = di.EncryptMessageForDevice(ctx, pt, dev, bundles[dev], nil, nil)
		if err != nil {
			return nil, "", false, err
		}
	}
	ct, ok := enc.Content.([]byte)
	if !ok {
		return nil, "", false, errors.New("enc node has no ciphertext")
	}
	return ct, enc.AttrGetter().String("type"), needIdentity, nil
}

// decryptInboundCallKey pulls the <enc> from the offer node and decrypts the
// Message{Call{CallKey}} under our Signal session.
func decryptInboundCallKey(ctx context.Context, cli *whatsmeow.Client, ev *events.CallOffer) ([]byte, error) {
	if ev.Data == nil {
		return nil, errors.New("offer has no data node")
	}
	enc, ok := ev.Data.GetOptionalChildByTag("enc")
	if !ok {
		return nil, errors.New("offer has no enc node")
	}
	isPreKey := enc.AttrGetter().String("type") == "pkmsg"
	pt, _, err := cli.DangerousInternals().DecryptDM(ctx, &enc, ev.From, isPreKey, ev.Timestamp)
	if err != nil {
		return nil, err
	}
	var msg waE2E.Message
	if err := proto.Unmarshal(pt, &msg); err != nil {
		return nil, err
	}
	key := msg.GetCall().GetCallKey()
	if len(key) == 0 {
		return nil, errors.New("offer message carried no callKey")
	}
	return key, nil
}
