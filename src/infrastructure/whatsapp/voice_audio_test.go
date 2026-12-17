package whatsapp

import (
	"context"
	"encoding/binary"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/require"
)

func TestBrowserAudioIsPrivateAndDuplex(t *testing.T) {
	peer := &fakeVoiceCall{id: "owned"}
	v := &VoiceCalls{direct: true, dial: func(context.Context, string) (voiceCall, error) { return peer, nil }}
	t.Cleanup(v.close)
	result, err := v.Start(t.Context(), call.StartCallRequest{Target: "15550000001", BrowserAudio: true})
	require.NoError(t, err)
	require.NotEmpty(t, result.AudioToken)
	require.Equal(t, "15550000001@s.whatsapp.net", result.PeerJID)
	status, _ := v.Status()
	require.Empty(t, status.AudioToken)
	for _, test := range []struct{ id, token string }{{"other", result.AudioToken}, {"owned", "wrong"}, {"owned", ""}} {
		_, err = v.OpenAudio(test.id, test.token)
		require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	}
	stream, err := v.OpenAudio("owned", result.AudioToken)
	require.NoError(t, err)
	_, err = v.OpenAudio("owned", result.AudioToken)
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	pcm := make([]byte, call.AudioFrameBytes)
	binary.LittleEndian.PutUint16(pcm, 0x4000)
	binary.LittleEndian.PutUint16(pcm[2:], 0x8000)
	stream.Send(pcm)
	require.Nil(t, peer.source, "do not play mic audio before acceptance")
	peer.accept()
	require.NotNil(t, peer.source)
	empty, err := peer.source.ReadFrame()
	require.NoError(t, err)
	require.Empty(t, empty, "pre-answer samples must never be queued")
	stream.Send(pcm)
	frame, err := peer.source.ReadFrame()
	require.NoError(t, err)
	require.Len(t, frame, 960)
	require.Equal(t, float32(.5), frame[0])
	require.Equal(t, float32(-1), frame[1])
	peer.sink(frame)
	require.Equal(t, pcm, <-stream.Receive)
	for i := 0; i < 20; i++ {
		p := make([]byte, call.AudioFrameBytes)
		p[0] = byte(i)
		stream.Send(p)
		peer.sink([]float32{float32(i) / 32768})
	}
	require.Len(t, stream.Receive, 3)
	require.Equal(t, byte(17), (<-stream.Receive)[0])
	frame, _ = peer.source.ReadFrame()
	require.Equal(t, float32(17)/32768, frame[0])
	v.dropAudio(v.current, true)
	require.Zero(t, peer.hangups, "late attach timer must not end an attached call")
	stream.Close()
	stream.Close()
	require.Equal(t, 1, peer.hangups)
	select {
	case <-stream.Done:
	default:
		t.Fatal("audio did not close")
	}
	status, _ = v.Status()
	require.Equal(t, "ended", status.State)
	require.Empty(t, status.AudioToken)
}

func TestBrowserAudioIncomingAndTimeout(t *testing.T) {
	v := &VoiceCalls{direct: true}
	t.Cleanup(v.close)
	peer := &fakeVoiceCall{id: "answer"}
	v.incoming(peer, "15550000001@s.whatsapp.net")
	_, err := v.OpenAudio("answer", "guess")
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	result, err := v.Answer(call.AnswerCallRequest{CallID: peer.id, BrowserAudio: true})
	require.NoError(t, err)
	require.NotEmpty(t, result.AudioToken)
	require.NotNil(t, peer.source)
	v.dropAudio(v.current, true)
	require.Equal(t, 1, peer.hangups)

	next := &fakeVoiceCall{id: "next"}
	v.incoming(next, "15550000002@s.whatsapp.net")
	result, err = v.Answer(call.AnswerCallRequest{CallID: next.id, BrowserAudio: true})
	require.NoError(t, err)
	stream, err := v.OpenAudio(next.id, result.AudioToken)
	require.NoError(t, err)
	next.end()
	select {
	case <-stream.Done:
	default:
		t.Fatal("remote end must close the socket")
	}
	stream.Close()
	require.Zero(t, next.hangups)
}
