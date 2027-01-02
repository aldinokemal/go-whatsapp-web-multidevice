// Package wire is the public GOWA direct voice protocol. A new pair of
// inherited pipes binds exactly one device generation and call.
package wire

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

const Protocol = 1
const FrameBytes = 1920
const MaxMessage = 256 << 10

// Leave space for base64, the call ID and JSON framing.
const MaxVideoBytes = 180 << 10

// Part carries only call signaling data. The parent supplies all stanza IDs,
// identities, Signal envelopes, privacy tokens and the outer call wrapper.
type Part struct {
	Tag      string
	Attrs    map[string]string `json:",omitempty"`
	Data     []byte            `json:",omitempty"`
	Children []Part            `json:",omitempty"`
}
type Message struct {
	Op       string
	Protocol int      `json:",omitempty"`
	Version  string   `json:",omitempty"`
	ID       string   `json:",omitempty"`
	Self     string   `json:",omitempty"`
	Peer     string   `json:",omitempty"`
	From     string   `json:",omitempty"`
	To       string   `json:",omitempty"`
	Devices  []string `json:",omitempty"`
	Key      []byte   `json:",omitempty"`
	Part     *Part    `json:",omitempty"`
	PCM      []byte   `json:",omitempty"`
	// Video advertises capability in hello and opts into a video offer
	// in incoming/outgoing. Frame carries one Annex-B H.264 access unit.
	Video       bool   `json:",omitempty"`
	Frame       []byte `json:",omitempty"`
	Orientation int    `json:",omitempty"`
	// Reason and Code explain "ended". Stats travels on "pong" and "ended".
	// All three are optional: a host or worker without them keeps working.
	Reason string `json:",omitempty"`
	Code   string `json:",omitempty"`
	Stats  *Stats `json:",omitempty"`
}

// Reasons a worker reports with "ended". Code carries WhatsApp's own reason
// or error code when there is one. Treat an unknown value as a plain end.
const (
	ReasonPeerEnded        = "peer_ended"        // the peer or WhatsApp terminated the call
	ReasonDeclined         = "declined"          // the callee declined an outgoing call
	ReasonServerError      = "server_error"      // WhatsApp refused the offer, for example 463
	ReasonRelayRefused     = "relay_refused"     // the relay rejected the allocation
	ReasonRelayTimeout     = "relay_timeout"     // no relay connection or allocation in time
	ReasonMediaLost        = "media_lost"        // an established relay went silent or closed
	ReasonUnsupportedMedia = "unsupported_media" // the peer chose a codec this worker lacks
)

// Stats are cumulative counters for one call. They never hold addresses,
// identities, keys or media.
type Stats struct {
	RelayPort       int    `json:",omitempty"` // port that completed the handshake
	Codec           string `json:",omitempty"` // outbound audio codec, mlow or opus
	PacketsSent     uint64 `json:",omitempty"` // audio and video RTP
	PacketsReceived uint64 `json:",omitempty"` // authenticated RTP
	AuthFailures    uint64 `json:",omitempty"` // media packets that failed authentication
	UnknownPayloads uint64 `json:",omitempty"` // authenticated RTP with an unsupported type
	LateAudio       uint64 `json:",omitempty"` // audio dropped as late or duplicate
	DecodeFailures  uint64 `json:",omitempty"` // audio packets the codec could not decode
	MissingAudio    uint64 `json:",omitempty"` // audio packets absent when a later one arrived
	DecodeError     string `json:",omitempty"` // why the last undecodable packet was rejected
}

func Write(w io.Writer, m Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > MaxMessage {
		return errors.New("voice message too large")
	}
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], uint32(len(b)))
	if _, err = w.Write(h[:]); err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}
func Read(r io.Reader) (m Message, err error) {
	var h [4]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	n := binary.BigEndian.Uint32(h[:])
	if n == 0 || n > MaxMessage {
		return m, errors.New("invalid voice message length")
	}
	b := make([]byte, n)
	if _, err = io.ReadFull(r, b); err != nil {
		return
	}
	err = json.Unmarshal(b, &m)
	return
}

// ValidVideo checks framing before an access unit enters a media queue.
// The orientation is the clockwise rotation in quarter turns.
func ValidVideo(frame []byte, orientation int) bool {
	if orientation < 0 || orientation > 3 || len(frame) < 4 || len(frame) > MaxVideoBytes {
		return false
	}
	if frame[0] != 0 || frame[1] != 0 {
		return false
	}
	i := 2
	if frame[i] == 0 {
		i++
	}
	if frame[i] != 1 || len(frame) <= i+1 {
		return false
	}
	header := frame[i+1]
	kind := header & 0x1f
	return header&0x80 == 0 && kind > 0 && kind < 24
}
