package call

import (
	"context"
	"mime/multipart"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
)

type ICallUsecase interface {
	StartCall(ctx context.Context, request StartCallRequest) (CallStatus, error)
	AnswerCall(ctx context.Context, request AnswerCallRequest) (CallStatus, error)
	HangupCall(ctx context.Context, callID string) (CallStatus, error)
	CallStatus(ctx context.Context, details bool) (CallStatus, error)
	OpenCallAudio(ctx context.Context, callID, token string) (*AudioStream, error)
	OpenCallVideo(ctx context.Context, callID, token string) (*MediaStream, error)
	ControlMedia(ctx context.Context, token string, request MediaRequest) (CallStatus, error)
	Recording(ctx context.Context, callID, token string) ([]byte, error)
	RejectCall(ctx context.Context, callerJID string, callID string) error
	ListCallLogs(ctx context.Context, request ListCallLogsRequest) (ListCallLogsResponse, error)
}

type StartCallRequest struct {
	Target       string `json:"target" form:"target"`
	TestTone     bool   `json:"test_tone" form:"test_tone"`
	BrowserAudio bool   `json:"browser_audio" form:"browser_audio"`
	Video        bool   `json:"video" form:"video"`
	MediaControl bool   `json:"media_control" form:"media_control"`
}

type AnswerCallRequest struct {
	CallID       string `json:"call_id" form:"call_id"`
	TestTone     bool   `json:"test_tone" form:"test_tone"`
	BrowserAudio bool   `json:"browser_audio" form:"browser_audio"`
	Video        bool   `json:"video" form:"video"`
	MediaControl bool   `json:"media_control" form:"media_control"`
}

type MediaRequest struct {
	CallID  string                `json:"call_id" form:"call_id"`
	Action  string                `json:"action" form:"action"`
	Consent bool                  `json:"consent" form:"consent"`
	Audio   *multipart.FileHeader `json:"-" form:"-"`
}

type CallStatus struct {
	CallID  string `json:"call_id,omitempty"`
	PeerJID string `json:"peer_jid,omitempty"`
	// Returned only to the browser that started or answered the call.
	AudioToken          string `json:"audio_token,omitempty"`
	VideoToken          string `json:"video_token,omitempty"`
	Video               bool   `json:"video,omitempty"`
	ReceivedVideoFrames int    `json:"received_video_frames,omitempty"`
	MediaToken          string `json:"media_token,omitempty"`
	Playing             bool   `json:"playing,omitempty"`
	Recording           bool   `json:"recording,omitempty"`
	RecordingReady      bool   `json:"recording_ready,omitempty"`
	Direction           string `json:"direction,omitempty"`
	State               string `json:"state"`
	ReceivedFrames      int    `json:"received_frames"`
	AudioDetected       bool   `json:"audio_detected"`
	// Only set when a status request asks for it. Published Go SDKs reject
	// unknown fields in this object.
	Details *CallDetails `json:"details,omitempty"`
}

// CallDetails explains how a call ended and what its media connection did.
type CallDetails struct {
	EndReason string      `json:"end_reason,omitempty"`
	EndCode   string      `json:"end_code,omitempty"`
	Media     *MediaStats `json:"media,omitempty"`
}

// MediaStats holds the worker's cumulative counters for one call. Its fields
// match wire.Stats.
type MediaStats struct {
	RelayPort       int    `json:"relay_port,omitempty"`
	Codec           string `json:"codec,omitempty"`
	PacketsSent     uint64 `json:"packets_sent"`
	PacketsReceived uint64 `json:"packets_received"`
	AuthFailures    uint64 `json:"auth_failures"`
	UnknownPayloads uint64 `json:"unknown_payloads"`
	LateAudio       uint64 `json:"late_audio"`
	DecodeFailures  uint64 `json:"decode_failures"`
	// Only in the server log. Published Go SDKs reject unknown fields here.
	MissingAudio uint64 `json:"-"`
	DecodeError  string `json:"-"`
}

// One 60 ms mono frame at 16 kHz, signed 16-bit little-endian PCM.
const AudioFrameBytes = 960 * 2

// AudioStream retains the original PCM-only API.
type AudioStream = MediaStream

// MediaStream is bound to one call and one media kind. Only video exchanges
// keyframe requests: Keyframe asks the browser, RequestKeyframe asks the peer.
// Both sockets share the same lifetime.
type MediaStream struct {
	Keyframe        <-chan struct{}
	RequestKeyframe func()
	Send            func([]byte)
	Receive         <-chan []byte
	Done            <-chan struct{}
	Close           func()
}

type RejectCallRequest struct {
	CallerJID string `json:"caller_jid" form:"caller_jid"`
	CallID    string `json:"call_id" form:"call_id"`
}

type ListCallLogsRequest struct {
	Limit   int    `json:"limit" query:"limit"`
	Offset  int    `json:"offset" query:"offset"`
	ChatJID string `json:"chat_jid" query:"chat_jid"`
}

type ListCallLogsResponse struct {
	Data       []CallLogInfo       `json:"data"`
	Pagination pagination.Metadata `json:"pagination"`
}

type CallLogInfo struct {
	ID           string       `json:"id"`
	ChatJID      string       `json:"chat_jid"`
	SenderJID    string       `json:"sender_jid"`
	Timestamp    string       `json:"timestamp"`
	IsFromMe     bool         `json:"is_from_me"`
	CallMetadata CallMetadata `json:"call_metadata"`
}

// CallMetadata mirrors the JSON stored on the synthetic call message row.
type CallMetadata struct {
	CallID         string `json:"call_id"`
	AutoRejected   bool   `json:"auto_rejected"`
	RemotePlatform string `json:"remote_platform,omitempty"`
	RemoteVersion  string `json:"remote_version,omitempty"`
	GroupJID       string `json:"group_jid,omitempty"`
}
