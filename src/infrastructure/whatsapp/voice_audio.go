package whatsapp

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"time"

	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
)

// The browser gets a single chance to attach. The token never enters status,
// history, device notifications or WebSocket URLs.
type browserAudio struct {
	token        string
	timeout      *time.Timer
	mic, speaker chan []byte
	done         chan struct{}
}

func (v *VoiceCalls) responseLocked(s *voiceSession, browser, media bool) domainCall.CallStatus {
	result := s.status
	if s != v.current || (!browser && !media) {
		return result
	}
	if media {
		result.MediaToken = rand.Text()
		s.media = &callMedia{owner: v, session: s, token: result.MediaToken}
	}
	if browser {
		a := &browserAudio{
			token: rand.Text(), done: make(chan struct{}),
			mic: make(chan []byte, 3), speaker: make(chan []byte, 3),
		}
		s.audio = a
		if s.status.Video {
			result.VideoToken = v.bindVideoLocked(s)
		}
		result.AudioToken = a.token
		a.timeout = time.AfterFunc(15*time.Second, func() { v.dropAudio(s, true) })
	}
	if result.State != "calling" {
		s.startPlayer()
	}
	return result
}

func (v *VoiceCalls) OpenAudio(id, token string) (*domainCall.AudioStream, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s := v.current
	if s == nil || s.status.CallID != id || s.audio == nil || s.busy ||
		!callTokenMatches(s.audio.token, token) {
		return nil, pkgError.ErrCallNotFound
	}
	a := s.audio
	a.token = ""
	if s.video == nil || s.video.token == "" {
		a.timeout.Stop()
		if s.video != nil && s.status.State != "calling" {
			// Video attached first. Its initial IDR was gated on audio.
			s.video.requestKeyframe()
		}
	}
	return &domainCall.AudioStream{
		Done: a.done, Receive: a.speaker,
		Send: func(pcm []byte) {
			v.mu.Lock()
			defer v.mu.Unlock()
			// Discard all microphone input until the other party has answered.
			if v.current == s && s.status.State != "calling" && !s.status.Playing && len(pcm) == domainCall.AudioFrameBytes {
				enqueueFrame(a.mic, pcm)
			}
		},
		Close: func() { v.dropAudio(s, false) },
	}, nil
}

func (v *VoiceCalls) dropAudio(s *voiceSession, timeout bool) {
	v.mu.Lock()
	if v.current != s || s.busy || (timeout && s.audio.token == "" && (s.video == nil || s.video.token == "")) {
		v.mu.Unlock()
		return
	}
	s.busy = true
	s.because(endBrowserLost)
	v.mu.Unlock()
	// Closing a browser tab must not strand an answered call on the server.
	_ = s.call.Hangup()
	v.finish(s)
}

// Each queue has one producer. Drop the oldest frame on congestion instead
// of delaying audio or blocking the WhatsApp media loop.
func enqueueFrame(q chan []byte, frame []byte) {
	select {
	case q <- frame:
		return
	default:
	}
	select {
	case <-q:
	default:
	}
	q <- frame
}

func (a *browserAudio) pushSpeaker(frame []float32) {
	pcm := make([]byte, len(frame)*2)
	for i, sample := range frame {
		binary.LittleEndian.PutUint16(pcm[2*i:], pcm16(sample))
	}
	enqueueFrame(a.speaker, pcm)
}

// The worker pulls one frame every 60 ms. A missing frame means silence.
func (a *browserAudio) ReadFrame() ([]float32, error) {
	select {
	case <-a.done:
		return nil, io.EOF
	case pcm := <-a.mic:
		return decodeCallPCM(pcm), nil
	default:
		return nil, nil
	}
}
