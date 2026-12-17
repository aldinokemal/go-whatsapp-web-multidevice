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
