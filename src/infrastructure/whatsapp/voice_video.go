package whatsapp

import (
	"crypto/rand"
	"strings"
	"time"

	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	b "go.mau.fi/whatsmeow/binary"
)

func isH264(enc string) bool {
	return strings.EqualFold(enc, "h.264") || strings.EqualFold(enc, "h264")
}

// Leave unsupported offers on the native path before reserving a call or
// launching a worker. Some peers omit their decoder list.
func compatibleVideoOffer(video b.Node) bool {
	attrs := video.AttrGetter()
	if !isH264(attrs.OptionalString("enc")) {
		return false
	}
	codecs := attrs.OptionalString("dec")
	if codecs == "" {
		return true
	}
	for codec := range strings.SplitSeq(codecs, ",") {
		if isH264(strings.TrimSpace(codec)) {
			return true
		}
	}
	return false
}

// The worker can propose only the initial H.264 advertisement. Standalone
// video transitions, nested stanzas and arbitrary binary content are excluded.
func validVideoSignal(action string, p wire.Part) bool {
	if len(p.Data) != 0 || len(p.Children) != 0 || p.Attrs["dec"] != "H264" {
		return false
	}
	switch action {
	case "offer":
		if !isH264(p.Attrs["enc"]) {
			return false
		}
	case "accept", "preaccept":
		if _, ok := p.Attrs["enc"]; ok {
			return false
		}
	default:
		return false
	}
	for key, v := range p.Attrs {
		switch key {
		case "dec", "enc":
		case "screen_width", "screen_height", "device_orientation":
			if v != "0" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (c *pluginCall) ReceiveVideo(sink func([]byte, int), keyframe func()) {
	c.mu.Lock()
	c.videoSink, c.keyframe = sink, keyframe
	c.mu.Unlock()
}

func (c *pluginCall) SendVideo(frame []byte, orientation int) {
	c.mu.Lock()
	p, request := c.proc, c.keyframe
	c.mu.Unlock()
	if c.video && p != nil && !c.Ended() {
		err := p.Send(wire.Message{Op: "video", ID: c.id, Frame: frame, Orientation: orientation})
		if err == voip.ErrVideoDropped {
			// This may have been the only black frame for a paused camera.
			if request != nil {
				request()
			}
		} else if err != nil {
			c.Abort()
		}
	}
}

func (c *pluginCall) RequestVideoKeyframe() {
	c.mu.Lock()
	p := c.proc
	c.mu.Unlock()
	if c.video && p != nil && !c.Ended() {
		// Best effort. Missing a picture must not stop audio.
		_ = p.Send(wire.Message{Op: "keyframe", ID: c.id})
	}
}

type browserVideo struct {
	token    string
	frames   chan []byte
	keyframe chan struct{}
	asked    time.Time // last request forwarded to the peer
}

// askPeerLocked keeps drops and browser requests from flooding the
// worker's command queue, which also carries audio and control.
func (video *browserVideo) askPeerLocked(call voiceCall) {
	if time.Since(video.asked) >= 200*time.Millisecond {
		video.asked = time.Now()
		call.RequestVideoKeyframe()
	}
}

func (video *browserVideo) requestKeyframe() {
	select {
	case video.keyframe <- struct{}{}:
	default:
	}
}

func (s *voiceSession) markActive() {
	if s.status.State != "active" {
		s.status.State = "active"
		if s.timer != nil {
			s.timer.Stop()
		}
	}
}

func (v *VoiceCalls) bindVideoLocked(s *voiceSession) string {
	video := &browserVideo{token: rand.Text(), frames: make(chan []byte, 2), keyframe: make(chan struct{}, 1)}
	s.video = video
	s.call.ReceiveVideo(func(frame []byte, orientation int) {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.current != s || s.status.State == "calling" || !wire.ValidVideo(frame, orientation) {
			return
		}
		s.markActive()
		s.status.ReceivedVideoFrames++
		// Keep the first picture in the same bounded queue during attachment.
		data := make([]byte, 1+len(frame))
		data[0] = byte(orientation)
		copy(data[1:], frame)
		if video.token == "" && len(video.frames) == cap(video.frames) {
			// A slow browser loses a picture here. Attachment requests its own IDR.
			video.askPeerLocked(s.call)
		}
		enqueueFrame(video.frames, data)
	}, video.requestKeyframe)
	return video.token
}

func (v *VoiceCalls) OpenVideo(id, token string) (*domainCall.MediaStream, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s := v.current
	if s == nil || s.status.CallID != id || s.busy || s.audio == nil || s.video == nil || !callTokenMatches(s.video.token, token) {
		return nil, pkgError.ErrCallNotFound
	}
	a, video := s.audio, s.video
	video.token = ""
	if s.status.State != "calling" {
		// Early frames may have arrived before the sink or fallen out of the queue.
		s.call.RequestVideoKeyframe()
	}
	if a.token == "" {
		a.timeout.Stop()
	}
	return &domainCall.MediaStream{
		Receive: video.frames, Keyframe: video.keyframe, Done: a.done,
		RequestKeyframe: func() {
			v.mu.Lock()
			defer v.mu.Unlock()
			// The worker only accepts this after an answer.
			if v.current == s && (s.status.State == "active" || s.status.State == "connecting") {
				video.askPeerLocked(s.call)
			}
		},
		Send: func(data []byte) {
			if len(data) < 2 || !wire.ValidVideo(data[1:], int(data[0])) {
				return
			}
			v.mu.Lock()
			allowed := v.current == s && !s.busy && a.token == "" && (s.status.State == "active" || s.status.State == "connecting")
			v.mu.Unlock()
			if allowed {
				s.call.SendVideo(data[1:], int(data[0]))
			}
		},
		Close: func() { v.dropAudio(s, false) },
	}, nil
}
