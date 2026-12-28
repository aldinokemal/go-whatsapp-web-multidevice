package whatsapp

import (
	"context"
	"encoding/binary"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/require"
)

func TestCallMediaLimitAndExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := &VoiceCalls{direct: true}
		defer v.close()
		p := &fakeVoiceCall{id: "limit"}
		v.incoming(p, "15550000001@s.whatsapp.net")
		grant, err := v.Answer(call.AnswerCallRequest{CallID: p.id, MediaControl: true})
		require.NoError(t, err)
		_, err = v.ControlMedia(p.id, grant.MediaToken, "start_recording", nil)
		require.NoError(t, err)
		p.sink([]float32{1})
		// Exercise the last tick without building five minutes of fixtures.
		v.current.media.recording.wav = make([]byte, maxRecordingBytes-4, maxRecordingBytes)
		_, err = p.source.ReadFrame()
		require.NoError(t, err)
		status, _ := v.Status()
		require.False(t, status.Recording)
		require.True(t, status.RecordingReady)
		time.Sleep(9 * time.Minute)
		wav, err := v.Recording(p.id, grant.MediaToken)
		require.NoError(t, err)
		require.Len(t, wav, maxRecordingBytes)
		time.Sleep(time.Minute)
		synctest.Wait()
		_, err = v.Recording(p.id, grant.MediaToken)
		require.ErrorIs(t, err, pkgError.ErrCallNotFound)
		status, _ = v.Status()
		require.False(t, status.RecordingReady)
	})
}

func TestCallMediaPlaybackAndRecording(t *testing.T) {
	peer := &fakeVoiceCall{id: "owned"}
	v := &VoiceCalls{direct: true, dial: func(context.Context, string) (voiceCall, error) { return peer, nil }}
	t.Cleanup(v.close)
	grant, err := v.Start(t.Context(), call.StartCallRequest{Target: "15550000001", MediaControl: true, BrowserAudio: true})
	require.NoError(t, err)
	id, key := grant.CallID, grant.MediaToken
	require.NotEmpty(t, key)
	require.NotEqual(t, grant.AudioToken, key)
	status, _ := v.Status()
	require.Empty(t, status.MediaToken)
	_, err = v.ControlMedia(id, grant.AudioToken, "start_recording", nil)
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	_, err = v.ControlMedia(id, key, "start_recording", nil)
	require.ErrorAs(t, err, new(pkgError.CallStateError))
	stream, err := v.OpenAudio(id, grant.AudioToken)
	require.NoError(t, err)
	clip := []byte{0, 64, 0, 32}
	status, err = v.ControlMedia(id, key, "play", clip)
	require.NoError(t, err)
	require.True(t, status.Playing)
	require.Nil(t, peer.source, "queued playback must wait for acceptance")
	peer.accept()
	status, err = v.ControlMedia(id, key, "start_recording", nil)
	require.NoError(t, err)
	require.True(t, status.Recording)
	peer.sink([]float32{-0.5, 0.125})
	mic := make([]byte, call.AudioFrameBytes)
	mic[1] = 96
	stream.Send(mic)
	out, err := peer.source.ReadFrame()
	require.NoError(t, err)
	require.Len(t, out, 960)
	require.Equal(t, []float32{0.5, 0.25, 0}, out[:3])
	status, _ = v.Status()
	require.False(t, status.Playing)
	out, err = peer.source.ReadFrame()
	require.NoError(t, err)
	require.Empty(t, out, "the microphone must not leak from playback")
	stream.Send(mic)
	out, err = peer.source.ReadFrame()
	require.NoError(t, err)
	require.Equal(t, float32(0.75), out[0])
	_, err = v.Recording(id, key)
	require.ErrorIs(t, err, pkgError.ErrCallNotFound, "unfinished recording must not be readable")
	peer.end()
	status, _ = v.Status()
	require.True(t, status.RecordingReady)
	require.False(t, status.Recording)
	require.Empty(t, status.MediaToken)
	wav, err := v.Recording(id, key)
	require.NoError(t, err)
	require.Len(t, wav, 44+3*960*4)
	require.Equal(t, "RIFF", string(wav[:4]))
	require.Equal(t, "WAVEfmt ", string(wav[8:16]))
	require.Equal(t, uint16(2), binary.LittleEndian.Uint16(wav[22:]))
	require.Equal(t, uint32(16000), binary.LittleEndian.Uint32(wav[24:]))
	require.Equal(t, uint32(len(wav)-44), binary.LittleEndian.Uint32(wav[40:]))
	require.Equal(t, []byte{0, 64, 0, 192, 0, 32, 0, 16}, wav[44:52], "left=sent right=peer")
	require.Equal(t, mic[:2], wav[44+2*960*4:46+2*960*4])
	for _, check := range []struct{ id, key string }{{"another", key}, {id, ""}, {id, "wrong"}} {
		_, err = v.Recording(check.id, check.key)
		require.ErrorIs(t, err, pkgError.ErrCallNotFound)
		_, err = v.ControlMedia(check.id, check.key, "discard_recording", nil)
		require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	}
	status, err = v.ControlMedia(id, key, "discard_recording", nil)
	require.NoError(t, err)
	require.False(t, status.RecordingReady)
	_, err = v.Recording(id, key)
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
}

func TestCallMediaIncomingAndIsolation(t *testing.T) {
	a, b := &VoiceCalls{direct: true}, &VoiceCalls{direct: true}
	t.Cleanup(a.close)
	t.Cleanup(b.close)
	answer := func(v *VoiceCalls) (*fakeVoiceCall, string) {
		p := &fakeVoiceCall{id: "shared"}
		v.incoming(p, "15550000001@s.whatsapp.net")
		status, err := v.Answer(call.AnswerCallRequest{CallID: p.id, MediaControl: true})
		require.NoError(t, err)
		return p, status.MediaToken
	}
	p, key := answer(a)
	_, other := answer(b)
	require.NotEqual(t, key, other)
	require.ErrorIs(t, b.CheckPlayback(p.id, key), pkgError.ErrCallNotFound)
	_, err := a.ControlMedia(p.id, key, "play", make([]byte, 2*call.AudioFrameBytes))
	require.NoError(t, err)
	require.ErrorAs(t, a.CheckPlayback(p.id, key), new(pkgError.CallStateError))
	_, err = a.ControlMedia(p.id, key, "stop_playback", nil)
	require.NoError(t, err)
	out, err := p.source.ReadFrame()
	require.NoError(t, err)
	require.Empty(t, out)
	_, err = a.ControlMedia(p.id, key, "start_recording", nil)
	require.NoError(t, err)
	p.sink([]float32{0.25})
	status, err := a.ControlMedia(p.id, key, "stop_recording", nil)
	require.NoError(t, err)
	require.True(t, status.RecordingReady)
	wav, err := a.Recording(p.id, key)
	require.NoError(t, err)
	require.Equal(t, []byte{0, 0, 0, 32}, wav[44:48])
	_, err = b.Recording(p.id, key)
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
	a.Disconnect()
	_, err = a.Recording(p.id, key)
	require.ErrorIs(t, err, pkgError.ErrCallNotFound)
}
