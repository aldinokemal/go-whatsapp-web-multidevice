package whatsapp

import (
	"context"
	"fmt"
	"io"
	"math"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const voiceSamples = domainCall.AudioFrameBytes / 2
const voiceRate = 16000

// End reasons decided here. The wire.Reason constants hold the worker's own.
// All of them are public values, listed in docs/voice-calls.md.
const (
	endLocalHangup     = "local_hangup"
	endLocalReject     = "local_reject"
	endNoAnswer        = "no_answer"
	endNoMedia         = "no_media"
	endBrowserLost     = "browser_disconnected"
	endSignalingFailed = "signaling_failed"
	endWorkerFailed    = "worker_failed"
	endUnknown         = "unknown"
	endDeviceLost      = "device_disconnected" // logged only, a disconnect clears the status
)

type voiceSource interface{ ReadFrame() ([]float32, error) }
type voiceSink func([]float32)
type voiceOffer struct {
	CallID       string
	Group, Video bool
}

// Keep the protocol handle private. A call ID is only valid on its owning client.
type voiceCall interface {
	ID() string
	Peer() types.JID
	Ended() bool
	Answer() error
	Reject() error
	Hangup() error
	Abort()
	Details() domainCall.CallDetails
	OnEnd(func())
	OnPeerAccept(func())
	Receive(voiceSink)
	Play(voiceSource)
	ReceiveVideo(func([]byte, int), func())
	SendVideo([]byte, int)
	RequestVideoKeyframe()
}

type voiceSession struct {
	call     voiceCall
	status   domainCall.CallStatus
	audio    *browserAudio
	video    *browserVideo
	media    *callMedia
	busy     bool
	reason   string // why this side ended the call
	timer    *time.Timer
	deadline time.Time // when the timer may end the call
	cancel   context.CancelFunc
}

// VoiceCalls owns at most one direct voice call per whatsmeow client.
// The lock protects state only. Signaling can synchronously fire OnEnd.
type VoiceCalls struct {
	generation uint64
	stale      string
	mu         sync.Mutex
	dial       func(context.Context, string) (voiceCall, error)
	ready      func() bool
	videoReady func() bool
	direct     bool
	closed     bool
	current    *voiceSession
	last       domainCall.CallStatus
	details    domainCall.CallDetails // of the last call
	saved      *callRecording
}

func (d *DeviceInstance) VoiceCalls(client *whatsmeow.Client) *VoiceCalls {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.client != client {
		return nil
	}
	return d.calls
}

func (v *VoiceCalls) setDirect(direct bool) {
	v.mu.Lock()
	v.direct = direct
	v.mu.Unlock()
}

func (v *VoiceCalls) allowOffer(offer voiceOffer) bool {
	if config.WhatsappAutoRejectCall || offer.Group || offer.CallID == "" || (offer.Video && !v.supportsVideo()) {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.direct && !v.closed && v.current == nil && (v.ready == nil || v.ready())
}

func (v *VoiceCalls) supportsVideo() bool { return v.videoReady != nil && v.videoReady() }

func (v *VoiceCalls) availableLocked() error {
	if v.current == nil && v.ready != nil && !v.ready() {
		return pkgError.DeviceStateError("voice plugin unavailable")
	}
	if v.closed || !v.direct {
		return pkgError.DeviceStateError("voice calls require a direct connection on this device")
	}
	return nil
}

func (v *VoiceCalls) Status() (domainCall.CallStatus, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.statusLocked()
}

// StatusDetails also explains how the call ended and what its media did. The
// last call stays readable without a worker, since a crash may have ended it.
func (v *VoiceCalls) StatusDetails() (domainCall.CallStatus, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	status, err := v.statusLocked()
	if v.current == nil && v.last.CallID != "" && v.direct && !v.closed {
		status, err = v.last, nil
	}
	if err != nil || status.State == "idle" {
		return status, err
	}
	details := v.details
	if v.current != nil {
		details = domainCall.CallDetails{Media: v.current.details().Media}
	}
	status.Details = &details
	return status, nil
}

func (v *VoiceCalls) statusLocked() (domainCall.CallStatus, error) {
	if err := v.availableLocked(); err != nil {
		return domainCall.CallStatus{}, err
	}
	if v.current != nil {
		return v.current.status, nil
	}
	if v.last.CallID != "" {
		return v.last, nil
	}
	return domainCall.CallStatus{State: "idle"}, nil
}

func (v *VoiceCalls) Start(ctx context.Context, request domainCall.StartCallRequest) (domainCall.CallStatus, error) {
	v.mu.Lock()
	if err := v.availableLocked(); err != nil {
		v.mu.Unlock()
		return domainCall.CallStatus{}, err
	}
	if v.current != nil {
		v.mu.Unlock()
		return domainCall.CallStatus{}, pkgError.CallStateError("device already has a call")
	}
	if request.Video && (!request.BrowserAudio || request.TestTone || !v.supportsVideo()) {
		v.mu.Unlock()
		return domainCall.CallStatus{}, pkgError.DeviceStateError("video requires browser audio and a video-capable worker")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	s := &voiceSession{cancel: cancel, status: domainCall.CallStatus{
		Direction: "outgoing", State: "calling", Video: request.Video, PeerJID: utils.FormatJID(request.Target).String(),
	}}
	v.current = s
	v.mu.Unlock()

	call, err := v.dial(ctx, request.Target)
	if err != nil {
		v.finish(s)
		logrus.WithError(err).Warn("Could not place voice call")
		if ctx.Err() != nil {
			return domainCall.CallStatus{}, ctx.Err()
		}
		return domainCall.CallStatus{}, pkgError.InternalServerError("could not place voice call")
	}
	v.mu.Lock()
	if v.current != s {
		v.mu.Unlock()
		call.Abort()
		return domainCall.CallStatus{}, pkgError.ErrNotConnected
	}
	s.call, s.status.CallID, s.cancel, s.busy = call, call.ID(), nil, false
	v.mu.Unlock()
	v.watch(s)
	call.OnPeerAccept(func() { v.accepted(s, request.TestTone) })
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.responseLocked(s, request.BrowserAudio, request.MediaControl), nil
}

func (v *VoiceCalls) reserveIncoming(call voiceCall, peer string, generation uint64, video bool) *voiceSession {
	v.mu.Lock()
	// An outgoing call or disconnect can win while the offer is decrypted.
	if v.closed || !v.direct || v.current != nil || v.generation != generation {
		v.mu.Unlock()
		call.Abort()
		return nil
	}
	s := &voiceSession{call: call, busy: true, status: domainCall.CallStatus{CallID: call.ID(), PeerJID: peer, Direction: "incoming", State: "ringing", Video: video}}
	v.current = s
	v.mu.Unlock()
	v.watch(s)
	return s
}

func (v *VoiceCalls) watch(s *voiceSession) {
	s.call.OnEnd(func() { v.finish(s) })
	// The remote peer can end an outbound call before Call returns.
	if s.call.Ended() {
		v.finish(s)
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.current == s {
		s.deadline = time.Now().Add(time.Minute)
		s.timer = time.AfterFunc(time.Minute, func() { v.expire(s) })
	}
}

func (v *VoiceCalls) expire(s *voiceSession) {
	v.mu.Lock()
	// An answer can extend the deadline while this callback waits for the lock.
	if v.current != s || s.status.State == "active" || time.Now().Before(s.deadline) {
		v.mu.Unlock()
		return
	}
	if s.busy {
		s.timer.Reset(time.Second)
		v.mu.Unlock()
		return
	}
	s.busy = true
	ringing := s.status.State == "ringing"
	if s.status.State == "connecting" {
		s.because(endNoMedia)
	} else {
		s.because(endNoAnswer)
	}
	v.mu.Unlock()
	if ringing {
		// Let other linked devices continue ringing.
		s.call.Abort()
	} else if err := s.call.Hangup(); err != nil {
		logrus.Warn("Could not signal voice call timeout")
	}
	v.finish(s)
}

func (v *VoiceCalls) finish(s *voiceSession) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.current == s {
		v.clearLocked()
		v.last, v.details = s.status, s.details()
	}
}

// because records why this side ends the call. The first reason wins, and the
// call may hold one already while its end callback waits for our lock.
func (s *voiceSession) because(reason string) {
	if s.reason == "" && (s.call == nil || s.call.Details().EndReason == "") {
		s.reason = reason
	}
}

func (s *voiceSession) details() (d domainCall.CallDetails) {
	if s.call != nil {
		d = s.call.Details()
	}
	if s.reason != "" {
		d.EndReason, d.EndCode = s.reason, ""
	}
	return d
}

func (s *voiceSession) logEnd() {
	if s.status.CallID == "" {
		return // Start logs why a call could not be placed.
	}
	d := s.details()
	entry := logrus.WithFields(logrus.Fields{
		"call_id": s.status.CallID, "reason": d.EndReason, "code": d.EndCode,
		"received_frames": s.status.ReceivedFrames, "received_video_frames": s.status.ReceivedVideoFrames,
	})
	if d.Media != nil {
		entry = entry.WithField("media", fmt.Sprintf("%+v", *d.Media))
	}
	entry.Info("Voice call ended")
}

func (v *VoiceCalls) clearLocked() {
	if s := v.current; s != nil {
		if s.timer != nil {
			s.timer.Stop()
		}
		if s.audio != nil {
			s.audio.timeout.Stop()
			close(s.audio.done)
		}
		if s.media != nil {
			v.stopRecordingLocked(s)
			s.media.playback = nil
			s.status.Playing = false
		}
		s.status.State = "ended"
		v.current = nil
		s.because(endUnknown)
		s.logEnd()
	}
}

// Disconnect stops the media loop without sending over a closed socket.
// whatsmeow reuses the client and its handlers after a reconnect.
func (v *VoiceCalls) Disconnect() { v.reset(false) }

func (v *VoiceCalls) close() { v.reset(true) }

func (v *VoiceCalls) reset(permanent bool) {
	if v == nil {
		return
	}
	v.mu.Lock()
	s := v.current
	v.generation++
	v.stale = ""
	v.closed = v.closed || permanent
	if s != nil {
		s.because(endDeviceLost)
	}
	v.clearLocked()
	v.forgetRecordingLocked()
	v.last, v.details = domainCall.CallStatus{}, domainCall.CallDetails{}
	v.mu.Unlock()
	if s != nil {
		if s.cancel != nil {
			s.cancel()
		}
		if s.call != nil {
			s.call.Abort()
		}
	}
}

func (v *VoiceCalls) Answer(request domainCall.AnswerCallRequest) (domainCall.CallStatus, error) {
	return v.control(request, "answer")
}

func (v *VoiceCalls) Hangup(id string) (domainCall.CallStatus, error) {
	return v.control(domainCall.AnswerCallRequest{CallID: id}, "hangup")
}

// RejectIfManaged leaves unmanaged offers on the native reject path.
// The webhook may have resolved the caller from a LID to a phone number.
func (v *VoiceCalls) RejectIfManaged(ctx context.Context, wa *whatsmeow.Client, caller types.JID, id string) (bool, error) {
	v.mu.Lock()
	s := v.current
	if s == nil || s.call == nil || s.status.CallID != id {
		ended := id != "" && v.last.CallID == id
		v.mu.Unlock()
		if ended {
			return true, pkgError.ErrCallNotFound
		}
		return false, nil
	}
	peer := s.call.Peer().ToNonAD()
	v.mu.Unlock()
	if peer != caller.ToNonAD() && utils.ResolveLIDToPhone(ctx, peer, wa).ToNonAD() != caller.ToNonAD() {
		return true, pkgError.ErrCallNotFound
	}
	_, err := v.control(domainCall.AnswerCallRequest{CallID: id}, "reject")
	return true, err
}

func (v *VoiceCalls) control(request domainCall.AnswerCallRequest, action string) (domainCall.CallStatus, error) {
	v.mu.Lock()
	s := v.current
	if s == nil || s.call == nil || s.status.CallID != request.CallID {
		v.mu.Unlock()
		return domainCall.CallStatus{}, pkgError.ErrCallNotFound
	}
	needsRinging := action == "answer" || action == "reject"
	if s.busy || needsRinging != (s.status.State == "ringing") {
		v.mu.Unlock()
		return domainCall.CallStatus{}, pkgError.CallStateError("action unavailable in current call state")
	}
	if action == "answer" && (request.Video != s.status.Video || request.Video && (!request.BrowserAudio || request.TestTone)) {
		v.mu.Unlock()
		return domainCall.CallStatus{}, pkgError.CallStateError("video must match the incoming offer and use browser audio")
	}
	s.busy = true
	switch action {
	case "reject":
		s.because(endLocalReject)
	case "hangup":
		s.because(endLocalHangup)
	}
	v.mu.Unlock()

	var err error
	switch action {
	case "answer":
		if err = s.call.Answer(); err == nil {
			v.accepted(s, request.TestTone)
		}
	case "reject":
		err = s.call.Reject()
	case "hangup":
		err = s.call.Hangup()
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	s.busy = false
	if err != nil {
		if action == "reject" && err == context.DeadlineExceeded {
			return domainCall.CallStatus{}, err
		}
		return domainCall.CallStatus{}, pkgError.InternalServerError("could not signal voice call action")
	}
	return v.responseLocked(s, request.BrowserAudio, request.MediaControl), nil
}

// Only count decoded audio after a human accepts. Relay allocation can happen
// earlier. Recording is a separate opt-in operation on the owning call.
func (v *VoiceCalls) accepted(s *voiceSession, tone bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.current != s {
		return
	}
	s.status.State = "connecting"
	if s.timer != nil {
		// Media gets its own minute, however long the call rang.
		s.deadline = time.Now().Add(time.Minute)
		s.timer.Reset(time.Minute)
	}
	s.call.Receive(func(frame []float32) {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.current != s || len(frame) == 0 {
			return
		}
		s.markActive()
		s.status.ReceivedFrames++
		if s.status.Recording {
			s.media.recording.receive(frame)
		}
		if s.audio != nil && s.audio.token == "" {
			s.audio.pushSpeaker(frame)
		}
		if !s.status.AudioDetected {
			for _, sample := range frame {
				if sample > 0.01 || sample < -0.01 {
					s.status.AudioDetected = true
					break
				}
			}
		}
	})
	if tone {
		s.call.Play(&testTone{})
	} else {
		s.startPlayer()
	}
}

func (s *voiceSession) startPlayer() {
	if s.media != nil {
		s.call.Play(s.media)
	} else if s.audio != nil {
		s.call.Play(s.audio)
	}
}

// Generate two half-second beeps directly in the player's native PCM format.
// Only the media loop reads frames. Concurrent shutdown has no resource to close.
type testTone struct{ sample int }

func (t *testTone) ReadFrame() ([]float32, error) {
	const rate = voiceRate
	if t.sample >= 4*rate {
		return nil, io.EOF
	}
	frame := make([]float32, voiceSamples)
	for i := range frame {
		pos := t.sample % (2 * rate)
		if pos >= rate && pos < rate+rate/2 {
			frame[i] = float32(0.168 * math.Sin(2*math.Pi*660*float64(pos)/rate))
		}
		t.sample++
	}
	return frame, nil
}
