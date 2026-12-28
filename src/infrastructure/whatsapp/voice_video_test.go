package whatsapp

import (
	"bytes"
	"context"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	"github.com/stretchr/testify/require"
	b "go.mau.fi/whatsmeow/binary"
	"testing"
	"time"
)

func (f *fakeVoiceCall) ReceiveVideo(sink func([]byte, int), keyframe func()) {
	f.videoSink, f.keyframe = sink, keyframe
}
func (f *fakeVoiceCall) RequestVideoKeyframe() { f.peerKeyframes++ }
func (f *fakeVoiceCall) SendVideo(frame []byte, orientation int) {
	f.sentVideo = append(f.sentVideo, append([]byte{byte(orientation)}, frame...))
}

func TestVideoBrowserSession(t *testing.T) {
	c := &fakeVoiceCall{id: "one"}
	v := &VoiceCalls{direct: true, dial: func(context.Context, string) (voiceCall, error) { return c, nil }}
	t.Cleanup(v.close)
	req := call.StartCallRequest{Target: "15550000001", BrowserAudio: true, Video: true}
	_, err := v.Start(t.Context(), req)
	require.Error(t, err, "an old worker must not silently start an audio call")
	v.videoReady = func() bool { return true }
	s, err := v.Start(t.Context(), req)
	require.NoError(t, err)
	require.True(t, s.Video)
	require.NotEmpty(t, s.VideoToken)
	require.NotEqual(t, s.VideoToken, s.AudioToken)
	status, err := v.Status()
	require.NoError(t, err)
	require.Empty(t, status.VideoToken)
	for _, bad := range []struct{ id, key string }{{"other", s.VideoToken}, {s.CallID, s.AudioToken}, {s.CallID, ""}} {
		_, err = v.OpenVideo(bad.id, bad.key)
		require.Error(t, err)
	}
	_, err = v.OpenAudio(s.CallID, s.VideoToken)
	require.Error(t, err)
	video, err := v.OpenVideo(s.CallID, s.VideoToken)
	require.NoError(t, err)
	_, err = v.OpenVideo(s.CallID, s.VideoToken)
	require.Error(t, err)
	audio, err := v.OpenAudio(s.CallID, s.AudioToken)
	require.NoError(t, err)
	v.dropAudio(v.current, true)
	require.Zero(t, c.hangups)
	data := []byte{2, 0, 0, 0, 1, 0x65, 7}
	video.Send(data)
	c.videoSink(data[1:], 2)
	require.Empty(t, c.sentVideo)
	require.Empty(t, video.Receive)
	video.RequestKeyframe()
	require.Zero(t, c.peerKeyframes, "the worker rejects a request before the answer")
	c.accept()
	video.Send(data)
	require.Equal(t, [][]byte{data}, c.sentVideo)
	c.videoSink(data[1:], 2)
	require.Equal(t, data, <-video.Receive)
	c.keyframe()
	require.Len(t, video.Keyframe, 1)
	video.RequestKeyframe()
	video.RequestKeyframe()
	require.Equal(t, 1, c.peerKeyframes, "a burst from the browser reaches the peer once")
	v.current.video.asked = time.Time{}
	for i := 0; i < 9; i++ {
		c.videoSink(append(bytes.Clone(data[1:]), byte(i)), 3)
	}
	require.Len(t, video.Receive, 2)
	require.Equal(t, 2, c.peerKeyframes, "seven dropped pictures ask the peer for one IDR")
	status, err = v.Status()
	require.NoError(t, err)
	require.Equal(t, "active", status.State)
	require.Equal(t, 10, status.ReceivedVideoFrames)
	video.Close()
	audio.Close()
	require.Equal(t, 1, c.hangups)
	video.Send(data)
	require.Len(t, c.sentVideo, 1)
	select {
	case <-audio.Done:
	default:
		t.Fatal("video close must stop audio")
	}
}

func TestVideoIncomingConsentAndAttachTimeout(t *testing.T) {
	old := config.WhatsappAutoRejectCall
	config.WhatsappAutoRejectCall = false
	t.Cleanup(func() { config.WhatsappAutoRejectCall = old })
	for _, first := range []string{"audio", "video"} {
		v := &VoiceCalls{direct: true, videoReady: func() bool { return true }}
		offer := voiceOffer{CallID: "v", Video: true}
		require.True(t, v.allowOffer(offer))
		offer.Group = true
		require.False(t, v.allowOffer(offer))
		c := &fakeVoiceCall{id: "v"}
		sess := v.reserveIncoming(c, "peer", v.generation, true)
		v.mu.Lock()
		sess.busy = false
		v.mu.Unlock()
		req := call.AnswerCallRequest{CallID: "v", BrowserAudio: true}
		_, err := v.Answer(req)
		require.Error(t, err)
		require.Zero(t, c.answers)
		req.Video = true
		s, err := v.Answer(req)
		require.NoError(t, err)
		if first == "audio" {
			_, err = v.OpenAudio("v", s.AudioToken)
		} else {
			_, err = v.OpenVideo("v", s.VideoToken)
		}
		require.NoError(t, err)
		v.dropAudio(sess, true)
		require.Equal(t, 1, c.hangups)
		_, err = v.OpenVideo("v", s.VideoToken)
		require.Error(t, err)
	}
}

func TestVideoSignalScope(t *testing.T) {
	for _, tc := range []struct {
		enc, dec string
		ok       bool
	}{
		{"h.264", "", true}, {"H264", "AV1, H264", true}, {"h.264", "av1", false}, {"av1", "H264", false}, {"", "H264", false},
	} {
		n := b.Node{Tag: "video", Attrs: b.Attrs{"enc": tc.enc, "dec": tc.dec}}
		require.Equal(t, tc.ok, compatibleVideoOffer(n))
	}
	part := callPart(&b.Node{Tag: "offer", Content: []b.Node{{Tag: "video", Attrs: b.Attrs{"enc": "h.264", "dec": "H264", "private": "no"}, Content: []byte("private")}}})
	require.Len(t, part.Children, 1)
	video := part.Children[0]
	require.Equal(t, map[string]string{"enc": "h.264", "dec": "H264"}, video.Attrs)
	require.Empty(t, video.Data)
	p := &pluginCall{}
	_, err := p.action(part)
	require.Error(t, err)
	p.video = true
	_, err = p.action(part)
	require.NoError(t, err)
	for _, bad := range []wire.Part{{Tag: "video", Attrs: video.Attrs, Data: []byte("other")}, {Tag: "video", Attrs: map[string]string{"dec": "H264", "enc": "av1"}}, {Tag: "video", Attrs: map[string]string{"dec": "H264", "enc": "h.264", "to": "other"}}} {
		_, err := p.action(wire.Part{Tag: "offer", Children: []wire.Part{bad}})
		require.Error(t, err)
	}
}

func TestVideoAttachAfterFirstPicture(t *testing.T) {
	for _, first := range []string{"audio", "video"} {
		t.Run(first, func(t *testing.T) {
			v := &VoiceCalls{direct: true, videoReady: func() bool { return true }}
			t.Cleanup(v.close)
			c := &fakeVoiceCall{id: "late"}
			s := v.reserveIncoming(c, "peer", v.generation, true)
			s.busy = false
			grant, err := v.Answer(call.AnswerCallRequest{CallID: "late", Video: true, BrowserAudio: true})
			require.NoError(t, err)
			idr := []byte{0, 0, 0, 1, 0x65, 2}
			c.videoSink(idr, 2)
			openAudio := func() {
				_, err := v.OpenAudio("late", grant.AudioToken)
				require.NoError(t, err)
			}
			if first == "audio" {
				openAudio()
			}
			video, err := v.OpenVideo("late", grant.VideoToken)
			require.NoError(t, err)
			require.Equal(t, 1, c.peerKeyframes)
			require.Len(t, video.Receive, 1)
			picture := <-video.Receive
			require.Equal(t, append([]byte{2}, idr...), picture)
			if first == "video" {
				video.Send(picture)
				require.Empty(t, c.sentVideo)
				openAudio()
				require.Len(t, video.Keyframe, 1)
			}
			video.Send(picture)
			require.Equal(t, [][]byte{picture}, c.sentVideo)
		})
	}
}
