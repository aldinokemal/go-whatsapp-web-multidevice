package wire

import (
	"bytes"
	"strings"
	"testing"
)

func TestVideoFraming(t *testing.T) {
	for _, p := range [][]byte{nil, {0, 0, 1}, {0, 0, 0, 1}, {0, 0, 1, 0}, {0, 0, 1, 0x85}, {0, 0, 1, 28}, {1, 2, 3, 4}} {
		if ValidVideo(p, 0) {
			t.Errorf("accepted frame %x", p)
		}
	}
	p := make([]byte, MaxVideoBytes+1)
	copy(p, []byte{0, 0, 0, 1, 0x65})
	if ValidVideo(p, 0) || ValidVideo(p[:7], 4) || ValidVideo(p[:7], -1) || !ValidVideo(p[1:7], 0) {
		t.Fatal("incorrect access unit bounds")
	}
	m := Message{Op: "video", Frame: p[:MaxVideoBytes], Orientation: 3, ID: strings.Repeat("a", 128)}
	var b bytes.Buffer
	if err := Write(&b, m); err != nil {
		t.Fatal(err)
	}
	got, err := Read(&b)
	if err != nil || !ValidVideo(got.Frame, got.Orientation) || !bytes.Equal(m.Frame, got.Frame) {
		t.Fatal("maximum video IPC frame did not roundtrip")
	}
}
