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
