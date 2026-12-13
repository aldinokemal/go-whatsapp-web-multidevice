package whatsapp

import (
	"crypto/subtle"
	"encoding/binary"
	"io"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
)

// One source for the lifetime of a media-enabled call. The codec clock drives
// both playback and recording, including silence between microphone packets.
type callMedia struct {
	owner     *VoiceCalls
	session   *voiceSession
	token     string
	playback  []byte
	recording *callRecording
}

func callTokenMatches(want, got string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

func (v *VoiceCalls) mediaSessionLocked(id, token string) (*voiceSession, error) {
	s := v.current
	if s == nil || s.status.CallID != id || s.media == nil || !callTokenMatches(s.media.token, token) {
		return nil, pkgError.ErrCallNotFound
	}
	if s.busy {
		return nil, pkgError.CallStateError("call control in progress")
	}
	return s, nil
}

// Check ownership before spending time decoding an upload. ControlMedia
// checks again after the decoder returns in case the call has ended.
func (v *VoiceCalls) CheckPlayback(id, token string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	s, err := v.mediaSessionLocked(id, token)
	if err == nil && s.status.Playing {
		return pkgError.CallStateError("stop the current playback first")
	}
	return err
}

func (v *VoiceCalls) ControlMedia(id, token, action string, pcm []byte) (call.CallStatus, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if action == "discard_recording" {
		if !v.ownsRecordingLocked(id, token) {
			return call.CallStatus{}, pkgError.ErrCallNotFound
		}
		v.forgetRecordingLocked()
		if v.current != nil && v.current.status.CallID == id {
			return v.current.status, nil
		}
		return call.CallStatus{CallID: id, State: "ended"}, nil
	}
	s, err := v.mediaSessionLocked(id, token)
	if err != nil {
		return call.CallStatus{}, err
	}
	switch action {
	case "play":
		if s.status.Playing {
			return call.CallStatus{}, pkgError.CallStateError("stop the current playback first")
		}
		if len(pcm) == 0 || len(pcm)%2 != 0 {
			return call.CallStatus{}, pkgError.ValidationError("invalid audio")
		}
		// Do not replay microphone audio that was queued before the clip.
		if s.audio != nil {
			for len(s.audio.mic) > 0 {
				<-s.audio.mic
			}
		}
		s.media.playback = pcm
		s.status.Playing = true
	case "stop_playback":
		s.media.playback = nil
		s.status.Playing = false
	case "start_recording":
		if s.status.State == "calling" {
			return call.CallStatus{}, pkgError.CallStateError("wait for the call to be answered")
		}
		if s.status.Recording || s.status.RecordingReady {
			return call.CallStatus{}, pkgError.CallStateError("this call already has a recording")
		}
		s.media.recording = &callRecording{id: s.status.CallID, token: s.media.token, wav: make([]byte, 44)}
		s.status.Recording = true
	case "stop_recording":
		if !s.status.Recording {
			return call.CallStatus{}, pkgError.CallStateError("recording is not active")
		}
		v.stopRecordingLocked(s)
	default:
		return call.CallStatus{}, pkgError.ValidationError("invalid call media action")
	}
	return s.status, nil
}

func (m *callMedia) ReadFrame() ([]float32, error) {
	v, s := m.owner, m.session
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.current != s {
		return nil, io.EOF
	}
	var frame []float32
	if len(m.playback) > 0 {
		n := min(len(m.playback), call.AudioFrameBytes)
		frame = decodeCallPCM(m.playback[:n])
		m.playback = m.playback[n:]
		if len(m.playback) == 0 {
			m.playback = nil
			s.status.Playing = false
		}
	} else if s.audio != nil {
		frame, _ = s.audio.ReadFrame()
	}
	if r := m.recording; r != nil {
		r.write(frame)
		if len(r.wav) >= maxRecordingBytes {
			v.stopRecordingLocked(s)
		}
	}
	return frame, nil
}

func decodeCallPCM(pcm []byte) []float32 {
	frame := make([]float32, voiceSamples)
	for i := 0; i < len(pcm)/2; i++ {
		frame[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
	}
	return frame
}

func pcm16(sample float32) uint16 { return uint16(int16(max(-32768, min(32767, sample*32768)))) }

const maxRecordingBytes = 44 + 5*60*voiceRate*4

// Record stereo PCM16 in memory only. Left is sent audio, right is the peer.
// A short FIFO smooths jitter without growing when the peer clock drifts.
type callRecording struct {
	id, token string
	wav       []byte
	peer      []float32
	expiry    *time.Timer
}

func (r *callRecording) receive(frame []float32) {
	r.peer = append(r.peer, frame...)
	const limit = 4 * voiceSamples
	if len(r.peer) > limit {
		r.peer = r.peer[len(r.peer)-limit:]
	}
}

func (r *callRecording) write(local []float32) {
	n := min(voiceSamples, (maxRecordingBytes-len(r.wav))/4)
	offset := len(r.wav)
	r.wav = append(r.wav, make([]byte, n*4)...)
	for i, sample := range local[:min(n, len(local))] {
		binary.LittleEndian.PutUint16(r.wav[offset+i*4:], pcm16(sample))
	}
	peerCount := min(n, len(r.peer))
	for i, sample := range r.peer[:peerCount] {
		binary.LittleEndian.PutUint16(r.wav[offset+i*4+2:], pcm16(sample))
	}
	r.peer = r.peer[peerCount:]
}

func (v *VoiceCalls) stopRecordingLocked(s *voiceSession) {
	r := s.media.recording
	if r == nil {
		return
	}
	s.media.recording = nil
	s.status.Recording = false
	for len(r.peer) > 0 && len(r.wav) < maxRecordingBytes {
		r.write(nil)
	}
	r.peer = nil
	if len(r.wav) == 44 {
		return
	}
	h := r.wav[:44]
	copy(h, "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(len(r.wav)-8))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 2)
	binary.LittleEndian.PutUint32(h[24:], voiceRate)
	binary.LittleEndian.PutUint32(h[28:], 4*voiceRate)
	binary.LittleEndian.PutUint16(h[32:], 4)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(len(r.wav)-44))
	v.forgetRecordingLocked()
	s.status.RecordingReady = true
	v.saved = r
	r.expiry = time.AfterFunc(10*time.Minute, func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.saved == r {
			v.forgetRecordingLocked()
		}
	})
}

func (v *VoiceCalls) forgetRecordingLocked() {
	if r := v.saved; r != nil {
		r.expiry.Stop()
		if v.last.CallID == r.id {
			v.last.RecordingReady = false
		}
		if v.current != nil && v.current.status.CallID == r.id {
			v.current.status.RecordingReady = false
		}
		v.saved = nil
	}
}

func (v *VoiceCalls) ownsRecordingLocked(id, token string) bool {
	return v.saved != nil && v.saved.id == id && callTokenMatches(v.saved.token, token)
}

func (v *VoiceCalls) Recording(id, token string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.ownsRecordingLocked(id, token) {
		return nil, pkgError.ErrCallNotFound
	}
	return v.saved.wav, nil // immutable after finalization
}
