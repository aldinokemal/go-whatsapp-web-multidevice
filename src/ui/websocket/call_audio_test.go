package websocket

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	"github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

type echoCalls struct {
	call.ICallUsecase
	closed    chan struct{}
	keyframes atomic.Int32
}

func TestKeyedCallSocketsCloseOnInvalidation(t *testing.T) {
	for _, tc := range []struct{ route, token string }{
		{"/call/audio", "private"}, {"/call/video", "private-video"},
	} {
		t.Run(tc.route, func(t *testing.T) {
			changed := make(chan struct{})
			app := fiber.New()
			app.Use(func(c fiber.Ctx) error {
				c.Locals("device_id", "desk")
				SetAccess(c, true, false, changed)
				return c.Next()
			})
			svc := &echoCalls{closed: make(chan struct{})}
			RegisterCallAudio(app, svc)
			RegisterCallVideo(app, svc)
			url := "ws://" + listenWebsocketTest(t, app) + tc.route + "?call_id=unique"
			_, res, err := websocket.DefaultDialer.Dial(url+"&device_id=other", nil)
			require.Error(t, err)
			require.NotNil(t, res)
			res.Body.Close()
			require.Equal(t, fiber.StatusForbidden, res.StatusCode)

			conn, res, err := websocket.DefaultDialer.Dial(url, nil)
			require.NoError(t, err)
			res.Body.Close()
			defer conn.Close()
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
			require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(tc.token)))
			_, data, err := conn.ReadMessage()
			require.NoError(t, err)
			require.Equal(t, "ready", string(data))
			close(changed)
			select {
			case <-svc.closed:
			case <-time.After(2 * time.Second):
				t.Fatal("invalidating the device key must release the call")
			}
		})
	}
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

func (s *echoCalls) OpenCallVideo(_ context.Context, id, token string) (*call.MediaStream, error) {
	if id != "unique" || token != "private-video" {
		return nil, errors.New("no video session")
	}
	data := make(chan []byte, 1)
	key := make(chan struct{}, 1)
	key <- struct{}{}
	return &call.MediaStream{Send: func(b []byte) { data <- b }, Receive: data, Keyframe: key, RequestKeyframe: func() { s.keyframes.Add(1) }, Done: s.closed, Close: func() { close(s.closed) }}, nil
}

func TestCallVideoSocket(t *testing.T) {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error { c.Locals("device_id", "desk"); return c.Next() })
	svc := &echoCalls{closed: make(chan struct{})}
	RegisterCallVideo(app, svc)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown(); _ = ln.Close() })
	base := "ws://" + ln.Addr().String() + "/call/video?call_id=unique&device_id="
	d := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
	for _, tc := range []struct {
		slot, origin string
		code         int
	}{{"other", "", 400}, {"desk", "https://invalid.example", 403}} {
		headers := http.Header{}
		if tc.origin != "" {
			headers.Set("Origin", tc.origin)
		}
		_, res, err := d.Dial(base+tc.slot, headers)
		require.Error(t, err)
		require.NotNil(t, res)
		res.Body.Close()
		require.Equal(t, tc.code, res.StatusCode)
	}
	open := func(token string) *websocket.Conn {
		conn, _, err := d.Dial(base+"desk", nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(token)))
		return conn
	}
	_, _, err = open("private").ReadMessage()
	require.Error(t, err, "audio token cannot grant access to video")
	c := open("private-video")
	for _, notice := range []string{"ready", "keyframe"} {
		kind, data, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, kind)
		require.Equal(t, notice, string(data))
	}
	frame := make([]byte, 8192)
	copy(frame, []byte{3, 0, 0, 0, 1, 0x65, 1})
	// The reader handles messages in order, so the echo confirms the request.
	require.NoError(t, c.WriteMessage(websocket.TextMessage, []byte("keyframe")))
	require.NoError(t, c.WriteMessage(websocket.BinaryMessage, frame))
	kind, data, err := c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, kind)
	require.Equal(t, frame, data)
	require.EqualValues(t, 1, svc.keyframes.Load())
	frame[0] = 4
	require.NoError(t, c.WriteMessage(websocket.BinaryMessage, frame))
	select {
	case <-svc.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("invalid orientation did not close stream")
	}
}
