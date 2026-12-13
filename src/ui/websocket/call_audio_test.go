package websocket

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	"github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

type echoCalls struct {
	call.ICallUsecase
	closed chan struct{}
}

func (s *echoCalls) OpenCallAudio(_ context.Context, id, token string) (*call.AudioStream, error) {
	if id != "unique" || token != "private" {
		return nil, errors.New("unknown call")
	}
	data := make(chan []byte, 1)
	return &call.AudioStream{
		Send:    func(buf []byte) { data <- buf },
		Receive: data, Done: s.closed, Close: func() { close(s.closed) },
	}, nil
}

func TestCallAudioSocket(t *testing.T) {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error { c.Locals("device_id", "desk"); return c.Next() })
	svc := &echoCalls{closed: make(chan struct{})}
	RegisterCallAudio(app, svc)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	base := "ws://" + ln.Addr().String() + "/call/audio?call_id=unique"
	dialer := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
	for _, test := range []struct {
		query, origin string
		status        int
	}{
		{"", "", 400}, {"&device_id=other", "", 400}, {"&device_id=desk", "https://untrusted.example", 403},
	} {
		header := http.Header{}
		if test.origin != "" {
			header.Set("Origin", test.origin)
		}
		_, res, err := dialer.Dial(base+test.query, header)
		require.Error(t, err)
		require.NotNil(t, res)
		res.Body.Close()
		require.Equal(t, test.status, res.StatusCode)
	}
	open := func(token string) *websocket.Conn {
		conn, _, err := dialer.Dial(base+"&device_id=desk", nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(token)))
		return conn
	}
	bad := open("wrong")
	_, _, err = bad.ReadMessage()
	require.Error(t, err)
	good := open("private")
	kind, data, err := good.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, kind)
	require.Equal(t, "ready", string(data))
	frame := make([]byte, call.AudioFrameBytes)
	frame[3] = 123
	require.NoError(t, good.WriteMessage(websocket.BinaryMessage, frame))
	kind, data, err = good.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, kind)
	require.Equal(t, frame, data)
	require.NoError(t, good.WriteMessage(websocket.BinaryMessage, frame[:5]))
	select {
	case <-svc.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("invalid frame did not release the call")
	}
}
