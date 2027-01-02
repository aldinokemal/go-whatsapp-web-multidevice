package whatsapp

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type fakeVoiceCall struct {
	id                                string
	peer                              types.JID
	end                               func()
	accept                            func()
	onAnswer                          func()
	sink                              voiceSink
	source                            voiceSource
	videoSink                         func([]byte, int)
	keyframe                          func()
	sentVideo                         [][]byte
	peerKeyframes                     int
	answers, rejects, hangups, aborts int
	details                           domainCall.CallDetails
}

func (f *fakeVoiceCall) ID() string                      { return f.id }
func (f *fakeVoiceCall) Peer() types.JID                 { return f.peer }
func (f *fakeVoiceCall) Ended() bool                     { return false }
func (f *fakeVoiceCall) Details() domainCall.CallDetails { return f.details }
func (f *fakeVoiceCall) OnEnd(fn func())                 { f.end = fn }
func (f *fakeVoiceCall) OnPeerAccept(fn func())          { f.accept = fn }
func (f *fakeVoiceCall) Receive(sink voiceSink)          { f.sink = sink }
func (f *fakeVoiceCall) Play(source voiceSource)         { f.source = source }
func (f *fakeVoiceCall) Answer() error {
	f.answers++
	if f.onAnswer != nil {
		f.onAnswer()
	}
	return nil
}
func (f *fakeVoiceCall) Reject() error { f.rejects++; f.end(); return nil }
func (f *fakeVoiceCall) Hangup() error { f.hangups++; f.end(); return nil }
func (f *fakeVoiceCall) Abort() {
	f.aborts++
	if f.end != nil {
		f.end()
	}
}

func TestVoiceOutgoingAudioAndCleanup(t *testing.T) {
	call := &fakeVoiceCall{id: "one"}
	v := &VoiceCalls{direct: true, dial: func(_ context.Context, target string) (voiceCall, error) {
		require.Equal(t, "15550000001", target)
		return call, nil
	}}
	t.Cleanup(v.close)
	status, err := v.Start(t.Context(), domainCall.StartCallRequest{Target: "15550000001", TestTone: true})
	require.NoError(t, err)
	require.Equal(t, "calling", status.State)
	require.Nil(t, call.source)
	require.Nil(t, call.sink)
	_, err = v.Start(t.Context(), domainCall.StartCallRequest{Target: "15550000001", TestTone: false})
	require.ErrorAs(t, err, new(pkgError.CallStateError))
	_, err = v.Answer(domainCall.AnswerCallRequest{CallID: "one", TestTone: true})
	require.ErrorAs(t, err, new(pkgError.CallStateError))
	call.accept()
	status, err = v.Status()
	require.NoError(t, err)
	require.Equal(t, "connecting", status.State)
	require.NotNil(t, call.source)
	require.NotNil(t, call.sink)
	call.sink(make([]float32, voiceSamples))
	status, _ = v.Status()
	require.Equal(t, "active", status.State)
	require.False(t, status.AudioDetected)

	// The public build exercises the PCM boundary without a private codec.
	for {
		pcm, err := call.source.ReadFrame()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		call.sink(pcm)
	}
	status, err = v.Hangup("one")
	require.NoError(t, err)
	require.Equal(t, "ended", status.State)
	require.Equal(t, 68, status.ReceivedFrames)
	require.True(t, status.AudioDetected)
	require.Equal(t, 1, call.hangups)
	_, err = v.Hangup("one")
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	second := &fakeVoiceCall{id: "two"}
	v.incoming(second, second.Peer().String())
	call.end()
	call.sink([]float32{1})
	status, _ = v.Status()
	require.Equal(t, "two", status.CallID)
	require.Zero(t, status.ReceivedFrames)
}

func TestVoiceIncomingOwnershipAndControls(t *testing.T) {
	a, b := &VoiceCalls{direct: true}, &VoiceCalls{direct: true}
	t.Cleanup(a.close)
	t.Cleanup(b.close)
	peer := types.NewJID("15550000001", types.DefaultUserServer)
	first, second := &fakeVoiceCall{id: "same", peer: peer}, &fakeVoiceCall{id: "same", peer: peer}
	a.incoming(first, first.Peer().String())
	_, err := b.Answer(domainCall.AnswerCallRequest{CallID: "same", TestTone: false})
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	b.incoming(second, second.Peer().String())
	first.onAnswer = func() {
		_, err := a.Answer(domainCall.AnswerCallRequest{CallID: "same", TestTone: false})
		require.ErrorAs(t, err, new(pkgError.CallStateError))
	}
	status, err := a.Answer(domainCall.AnswerCallRequest{CallID: "same", TestTone: false})
	require.NoError(t, err)
	require.Equal(t, "connecting", status.State)
	require.Nil(t, first.source)
	require.Equal(t, 1, first.answers)
	require.Zero(t, second.answers)
	_, err = a.Answer(domainCall.AnswerCallRequest{CallID: "same", TestTone: false})
	require.ErrorAs(t, err, new(pkgError.CallStateError))
	handled, err := b.RejectIfManaged(t.Context(), nil, types.EmptyJID, "same")
	require.True(t, handled)
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	handled, err = b.RejectIfManaged(t.Context(), nil, peer, "different")
	require.False(t, handled)
	require.NoError(t, err)
	handled, err = b.RejectIfManaged(t.Context(), nil, peer, "same")
	require.True(t, handled)
	require.NoError(t, err)
	require.Equal(t, 1, second.rejects)
	handled, err = b.RejectIfManaged(t.Context(), nil, peer, "same")
	require.True(t, handled, "a repeated reject must not fall back to native signaling")
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	a.Disconnect()
	require.Equal(t, 1, first.aborts)
	status, err = a.Status()
	require.NoError(t, err)
	require.Equal(t, "idle", status.State)
}

func TestVoiceAnswerToneAndEarlyTermination(t *testing.T) {
	v := &VoiceCalls{direct: true}
	t.Cleanup(v.close)
	first := &fakeVoiceCall{id: "first"}
	v.incoming(first, first.Peer().String())
	require.Nil(t, first.source)
	_, err := v.Answer(domainCall.AnswerCallRequest{CallID: "first", TestTone: true})
	require.NoError(t, err)
	require.NotNil(t, first.source)
	first.end()
	second := &fakeVoiceCall{id: "second"}
	v.incoming(second, second.Peer().String())
	second.onAnswer = second.end
	status, err := v.Answer(domainCall.AnswerCallRequest{CallID: "second", TestTone: true})
	require.NoError(t, err)
	require.Equal(t, "ended", status.State)
	require.Nil(t, second.source)
	require.Nil(t, second.sink)
}

func TestVoiceGateAndTimeout(t *testing.T) {
	orig := config.WhatsappAutoRejectCall
	t.Cleanup(func() { config.WhatsappAutoRejectCall = orig })
	v := &VoiceCalls{direct: true}
	t.Cleanup(v.close)
	offer := voiceOffer{CallID: "a"}
	config.WhatsappAutoRejectCall = true
	require.False(t, v.allowOffer(offer))
	config.WhatsappAutoRejectCall = false
	require.False(t, v.allowOffer(voiceOffer{CallID: "a", Group: true}))
	require.False(t, v.allowOffer(voiceOffer{CallID: "a", Video: true}))
	require.True(t, v.allowOffer(offer))
	call := &fakeVoiceCall{id: "a"}
	v.incoming(call, call.Peer().String())
	require.False(t, v.allowOffer(offer))
	expireNow(v)
	require.Equal(t, 1, call.aborts)
	require.Zero(t, call.rejects)
	require.True(t, v.allowOffer(offer))
	v.setDirect(false)
	require.False(t, v.allowOffer(offer))
	_, err := v.Start(t.Context(), domainCall.StartCallRequest{Target: "15550000001", TestTone: false})
	require.ErrorAs(t, err, new(pkgError.DeviceStateError))
}

func TestVoiceDisconnectCancelsDial(t *testing.T) {
	started := make(chan struct{})
	v := &VoiceCalls{direct: true, dial: func(ctx context.Context, _ string) (voiceCall, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	done := make(chan error, 1)
	go func() {
		_, err := v.Start(t.Context(), domainCall.StartCallRequest{Target: "15550000001", TestTone: false})
		done <- err
	}()
	<-started
	v.Disconnect()
	require.ErrorIs(t, <-done, context.Canceled)
	status, err := v.Status()
	require.NoError(t, err)
	require.Equal(t, "idle", status.State)
}

func TestVoiceClientFollowsStartupAdoption(t *testing.T) {
	old, proxy := config.WhatsappVoIPEnabled, config.WhatsappProxy
	oldOS, oldPlatform := store.DeviceProps.Os, store.DeviceProps.PlatformType
	t.Cleanup(func() {
		config.WhatsappVoIPEnabled, config.WhatsappProxy = old, proxy
		store.DeviceProps.Os, store.DeviceProps.PlatformType = oldOS, oldPlatform
	})
	config.WhatsappVoIPEnabled = true
	config.WhatsappProxy = ""
	m := NewDeviceManager(newTestSQLStore(t), nil, nil)
	t.Cleanup(m.DisconnectAll)
	jid := types.NewADJID("15550000001", 0, 2)
	client := whatsmeow.NewClient(&store.Device{ID: &jid}, nil)
	startup := NewDeviceInstance(jid.String(), client, nil)
	startup.calls = m.registerHandlers(client)
	calls := startup.calls
	require.NotNil(t, calls)
	m.EnsureDefault(startup)
	m.loadFromRegistry([]*domainChatStorage.DeviceRecord{{DeviceID: "sales", JID: jid.ToNonAD().String(), ADJID: jid.String()}})
	inst, err := m.EnsureClient(t.Context(), "sales")
	require.NoError(t, err)
	require.Nil(t, startup.VoiceCalls(client))
	require.Same(t, calls, inst.VoiceCalls(client))
	m.AddDevice(NewDeviceInstance("desk", nil, nil))
	desk, err := m.EnsureClient(t.Context(), "desk")
	require.NoError(t, err)
	require.NotNil(t, desk.VoiceCalls(desk.GetClient()))
	require.NotSame(t, calls, desk.VoiceCalls(desk.GetClient()))
	require.Nil(t, desk.VoiceCalls(client))

	// Exercise the registered handlers with a non-voice offer, with no live network.
	quietLog(t)
	got := captureDeviceWebhooks(t)
	peer := types.NewJID("15550000002", types.DefaultUserServer)
	meta := types.BasicCallMeta{CallCreator: peer, From: peer, CallID: "video"}
	offer := &events.CallOffer{BasicCallMeta: meta, Data: &waBinary.Node{Tag: "offer", Content: []waBinary.Node{{Tag: "video"}}}}
	for _, ev := range []struct {
		event any
		name  string
	}{
		{offer, "call.offer"},
		{&events.CallAccept{BasicCallMeta: meta}, "call.accept"},
		{&events.CallReject{BasicCallMeta: meta}, "call.reject"},
		{&events.CallTerminate{BasicCallMeta: meta}, "call.terminate"},
	} {
		require.False(t, client.DangerousInternals().DispatchEvent(ev.event))
		body := recvWebhook(t, got).body
		require.Equal(t, ev.name, body["event"])
		if ev.name == "call.offer" {
			require.Equal(t, true, body["payload"].(map[string]any)["video"])
		}
		require.Equal(t, "sales", body["device_id"])
	}
	config.WhatsappProxy = "http://localhost:1234"
	_, err = m.ApplyDeviceProxy("sales")
	require.NoError(t, err)
	_, err = calls.Status()
	require.ErrorAs(t, err, new(pkgError.DeviceStateError))
	inst.ResetClient()
	require.Nil(t, inst.VoiceCalls(client))
}

func (v *VoiceCalls) incoming(call voiceCall, peer string) {
	if s := v.reserveIncoming(call, peer, v.generation, false); s != nil {
		v.mu.Lock()
		s.busy = false
		v.mu.Unlock()
	}
}
func TestVoiceDisconnectRevokesPendingOffer(t *testing.T) {
	v := &VoiceCalls{direct: true}
	old := v.generation
	v.Disconnect()
	c := &fakeVoiceCall{id: "old"}
	require.Nil(t, v.reserveIncoming(c, "peer", old, false))
	require.Equal(t, 1, c.aborts)
}

// expireNow ends the call as if its time limit had just passed.
func expireNow(v *VoiceCalls) {
	v.current.deadline = time.Now()
	v.expire(v.current)
}

func TestVoiceAnswerRestartsTimeLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in, out := &fakeVoiceCall{id: "in"}, &fakeVoiceCall{id: "out"}
		answering := &VoiceCalls{direct: true}
		calling := &VoiceCalls{direct: true, dial: func(context.Context, string) (voiceCall, error) { return out, nil }}
		defer answering.close()
		defer calling.close()
		answering.incoming(in, "15550000001@s.whatsapp.net")
		_, err := calling.Start(t.Context(), domainCall.StartCallRequest{Target: "15550000001"})
		require.NoError(t, err)
		time.Sleep(50 * time.Second)
		_, err = answering.Answer(domainCall.AnswerCallRequest{CallID: "in"})
		require.NoError(t, err)
		out.accept()
		state := func(want string) {
			t.Helper()
			synctest.Wait()
			for _, v := range []*VoiceCalls{answering, calling} {
				status, err := v.Status()
				require.NoError(t, err)
				require.Equal(t, want, status.State)
			}
		}
		for _, v := range []*VoiceCalls{answering, calling} {
			v.expire(v.current) // a ringing timeout that was waiting for the lock
		}
		state("connecting")
		time.Sleep(59 * time.Second)
		state("connecting")
		time.Sleep(time.Second)
		state("ended")
		require.Equal(t, 1, in.hangups)
		require.Equal(t, 1, out.hangups)
	})
}

func TestVoiceEndReasons(t *testing.T) {
	media := &domainCall.MediaStats{RelayPort: 3480, Codec: "mlow", PacketsSent: 7}
	for name, tc := range map[string]struct {
		run          func(*testing.T, *VoiceCalls, *fakeVoiceCall)
		reason, code string
	}{
		"hangup": {func(t *testing.T, v *VoiceCalls, c *fakeVoiceCall) {
			c.accept()
			_, err := v.Hangup(c.id)
			require.NoError(t, err)
		}, "local_hangup", ""},
		"no answer": {func(_ *testing.T, v *VoiceCalls, _ *fakeVoiceCall) { expireNow(v) }, "no_answer", ""},
		"no media": {func(_ *testing.T, v *VoiceCalls, c *fakeVoiceCall) {
			c.accept()
			expireNow(v)
		}, "no_media", ""},
		"browser gone": {func(_ *testing.T, v *VoiceCalls, _ *fakeVoiceCall) { v.dropAudio(v.current, false) }, "browser_disconnected", ""},
		"worker reason": {func(_ *testing.T, _ *VoiceCalls, c *fakeVoiceCall) {
			c.details.EndReason, c.details.EndCode = "server_error", "463"
			c.end()
		}, "server_error", "463"},
		"first reason wins": {func(_ *testing.T, v *VoiceCalls, c *fakeVoiceCall) {
			c.details.EndReason = "declined"
			expireNow(v)
		}, "declined", ""},
		"unexplained": {func(_ *testing.T, _ *VoiceCalls, c *fakeVoiceCall) { c.end() }, "unknown", ""},
	} {
		t.Run(name, func(t *testing.T) {
			c := &fakeVoiceCall{id: "one", details: domainCall.CallDetails{Media: media}}
			v := &VoiceCalls{direct: true, dial: func(context.Context, string) (voiceCall, error) { return c, nil }}
			t.Cleanup(v.close)
			idle, err := v.StatusDetails()
			require.NoError(t, err)
			require.Nil(t, idle.Details)
			started, err := v.Start(t.Context(), domainCall.StartCallRequest{Target: "15550000001", BrowserAudio: true})
			require.NoError(t, err)
			require.Nil(t, started.Details)
			live, err := v.StatusDetails()
			require.NoError(t, err)
			require.Equal(t, &domainCall.CallDetails{Media: media}, live.Details)

			tc.run(t, v, c)
			ended, err := v.StatusDetails()
			require.NoError(t, err)
			require.Equal(t, "ended", ended.State)
			require.Equal(t, &domainCall.CallDetails{EndReason: tc.reason, EndCode: tc.code, Media: media}, ended.Details)
			plain, err := v.Status()
			require.NoError(t, err)
			require.Nil(t, plain.Details, "strict clients must not see the opt-in object")

			v.Disconnect()
			idle, err = v.StatusDetails()
			require.NoError(t, err)
			require.Equal(t, domainCall.CallStatus{State: "idle"}, idle)
		})
	}
	v, c := &VoiceCalls{direct: true}, &fakeVoiceCall{id: "in"}
	v.incoming(c, "15550000001@s.whatsapp.net")
	_, err := v.control(domainCall.AnswerCallRequest{CallID: "in"}, "reject")
	require.NoError(t, err)
	status, err := v.StatusDetails()
	require.NoError(t, err)
	require.Equal(t, "local_reject", status.Details.EndReason)
}

func TestVoiceLogsFinishedAndFailedCalls(t *testing.T) {
	hook := logtest.NewGlobal()
	lines := func(message string) (found []logrus.Fields) {
		for _, entry := range hook.AllEntries() {
			if entry.Message == message {
				found = append(found, entry.Data)
			}
		}
		return found
	}
	t.Cleanup(func() { logrus.StandardLogger().ReplaceHooks(make(logrus.LevelHooks)) })
	c := &fakeVoiceCall{id: "one", details: domainCall.CallDetails{EndReason: "peer_ended", EndCode: "timeout", Media: &domainCall.MediaStats{PacketsSent: 7, MissingAudio: 2, DecodeError: "bad_frame-50-pt120-len63"}}}
	dialErr := errors.New("no route")
	v := &VoiceCalls{direct: true, dial: func(context.Context, string) (voiceCall, error) { return c, dialErr }}
	t.Cleanup(v.close)
	_, err := v.Start(t.Context(), domainCall.StartCallRequest{Target: "15550000001"})
	require.Equal(t, pkgError.InternalServerError("could not place voice call"), err)
	require.Equal(t, []logrus.Fields{{logrus.ErrorKey: dialErr}}, lines("Could not place voice call"))
	require.Empty(t, lines("Voice call ended"))

	dialErr = nil
	_, err = v.Start(t.Context(), domainCall.StartCallRequest{Target: "15550000001"})
	require.NoError(t, err)
	c.end()
	c.end()
	require.Equal(t, []logrus.Fields{{
		"call_id": "one", "reason": "peer_ended", "code": "timeout", "received_frames": 0, "received_video_frames": 0,
		"media": "{RelayPort:0 Codec: PacketsSent:7 PacketsReceived:0 AuthFailures:0 UnknownPayloads:0 LateAudio:0 DecodeFailures:0 MissingAudio:2 DecodeError:bad_frame-50-pt120-len63}",
	}}, lines("Voice call ended"))
}

// The reason matters most right after a crash, while the worker is unavailable.
func TestVoiceDetailsOutliveTheWorker(t *testing.T) {
	ready := true
	v := &VoiceCalls{direct: true, ready: func() bool { return ready }}
	_, err := v.StatusDetails()
	require.NoError(t, err)
	call := &fakeVoiceCall{id: "A", details: domainCall.CallDetails{EndReason: "worker_failed"}}
	v.incoming(call, "15550000001@s.whatsapp.net")
	ready = false
	call.Abort()

	status, err := v.StatusDetails()
	require.NoError(t, err)
	require.Equal(t, "ended", status.State)
	require.Equal(t, "worker_failed", status.Details.EndReason)
	_, err = v.Status()
	require.Error(t, err, "the default status is unchanged")

	v.setDirect(false)
	_, err = v.StatusDetails()
	require.Error(t, err)
	v.setDirect(true)
	v.Disconnect()
	_, err = v.StatusDetails()
	require.Error(t, err)
}
