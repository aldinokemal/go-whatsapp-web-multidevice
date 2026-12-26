package websocket

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/fasthttp/websocket"
	fiberws "github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	go RunHub()
	m.Run()
}

type recordingConn struct {
	mu   sync.Mutex
	msgs [][]byte
}

func (c *recordingConn) WriteMessage(_ int, data []byte) error {
	c.mu.Lock()
	c.msgs = append(c.msgs, append([]byte(nil), data...))
	c.mu.Unlock()
	return nil
}

func (c *recordingConn) SetWriteDeadline(time.Time) error { return nil }

func (c *recordingConn) Close() error { return nil }

func (c *recordingConn) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.msgs)
}

type blockingConn struct {
	mu       sync.Mutex
	deadline time.Time
	once     sync.Once
	done     chan struct{}
}

func newBlockingConn() *blockingConn {
	return &blockingConn{done: make(chan struct{})}
}

func (c *blockingConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return nil
}

func (c *blockingConn) WriteMessage(int, []byte) error {
	c.mu.Lock()
	deadline := c.deadline
	c.mu.Unlock()
	var timer <-chan time.Time
	if !deadline.IsZero() {
		timer = time.After(time.Until(deadline))
	}
	select {
	case <-timer:
		return errors.New("write deadline exceeded")
	case <-c.done:
		return errors.New("stalled client disconnected")
	}
}

func (c *blockingConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}

func waitForClients(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		clientsMu.Lock()
		got := len(clients)
		clientsMu.Unlock()
		if got >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d websocket clients", n)
}

// waitForSockets waits until exactly n subscribers on a real websocket are
// registered. The fake connections of the hub tests are not counted.
func waitForSockets(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got := 0
		clientsMu.Lock()
		for sub := range clients {
			if _, ok := sub.conn.(*fiberws.Conn); ok {
				got++
			}
		}
		clientsMu.Unlock()
		if got == n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d websocket connections", n)
}

func TestHubDoesNotBlockWhenClientStopsReading(t *testing.T) {
	prevTimeout := writeTimeout
	prevQueue := clientQueueSize
	// Longer than the publish timeout so a hub that writes synchronously fails the test.
	writeTimeout = 2 * time.Second
	clientQueueSize = 1
	t.Cleanup(func() {
		writeTimeout = prevTimeout
		clientQueueSize = prevQueue
	})

	stalled := newBlockingConn()
	healthy := &recordingConn{}
	// The healthy queue holds both broadcasts, so only the stalled client can
	// be dropped as slow.
	subs := []*subscriber{newSubscriber(stalled, nil), {conn: healthy, send: make(chan []byte, 2), done: make(chan struct{})}}
	// Runs before the cleanup above: the writers read writeTimeout, so they
	// must exit before it is restored.
	t.Cleanup(func() {
		for _, sub := range subs {
			sub.failSlow()
			<-sub.done
		}
	})

	for _, sub := range subs {
		sub.deviceID = "slot"
		Register <- sub
	}
	waitForClients(t, 2)

	send := func() time.Duration {
		t.Helper()
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		if !Publish(ctx, BroadcastMessage{DeviceID: "slot", Code: "PING", Message: "still going"}) {
			t.Fatal("publish blocked or was cancelled while a client was stalled")
		}
		return time.Since(start)
	}

	if elapsed := send(); elapsed > 150*time.Millisecond {
		t.Fatalf("first publish took %s; the hub waited on the stalled client", elapsed)
	}
	if elapsed := send(); elapsed > 150*time.Millisecond {
		t.Fatalf("second publish took %s; a full or stalled client blocked the hub", elapsed)
	}

	deadline := time.Now().Add(time.Second)
	for healthy.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if healthy.count() < 2 {
		t.Fatalf("healthy client received %d of 2 broadcasts while another client was stalled", healthy.count())
	}
}

func websocketTestServer(t *testing.T, service deviceReader) string {
	t.Helper()
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		if id := c.Get("X-Device-Id"); id != "" {
			c.Locals("device_id", id)
		}
		return c.Next()
	})
	RegisterRoutes(app, service)
	return listenWebsocketTest(t, app)
}

func listenWebsocketTest(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
	})
	go func() {
		_ = app.Listener(ln, fiber.ListenConfig{
			DisableStartupMessage: true,
			GracefulContext:       ctx,
			ShutdownTimeout:       time.Second,
		})
	}()

	return ln.Addr().String()
}

func TestSocketAccessPinsFiltersAndInvalidates(t *testing.T) {
	changed := make(chan struct{})
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		if c.Query("access") != "missing" {
			c.Locals("device_id", "a")
		}
		SetAccess(c, c.Query("access") != "basic", c.Query("access") == "session", changed)
		return c.Next()
	})
	RegisterRoutes(app, testDevices{})
	endpoint := "ws://" + listenWebsocketTest(t, app) + "/ws?events=*&access="
	for _, query := range []string{"read&device_id=b", "missing&device_id=a"} {
		_, resp, err := websocket.DefaultDialer.Dial(endpoint+query, nil)
		require.Error(t, err)
		require.NotNil(t, resp)
		resp.Body.Close()
		require.Equal(t, fiber.StatusForbidden, resp.StatusCode)
	}

	t.Cleanup(func() { waitForSockets(t, 0) })
	dial := func(query string) *websocket.Conn {
		conn, resp, err := websocket.DefaultDialer.Dial(endpoint+query, nil)
		require.NoError(t, err)
		resp.Body.Close()
		t.Cleanup(func() { _ = conn.Close() })
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
		return conn
	}
	reader, session, basic := dial("read"), dial("session"), dial("basic&device_id=a")
	waitForSockets(t, 3)

	PublishEvent("b", "message", map[string]any{"payload": "other"})
	PublishEvent("a", "device.qr", map[string]any{"payload": "private"})
	for _, code := range []string{"PASSKEY_REQUEST", "PASSKEY_CONFIRMATION", "PASSKEY_ERROR"} {
		broadcastMessage(BroadcastMessage{DeviceID: "a", Code: code}, "")
	}
	body := map[string]any{"payload": map[string]any{"body": "hello", "raw": "private"}}
	PublishEvent("a", "message", body)
	for _, conn := range []*websocket.Conn{reader, session, basic} {
		var frame BroadcastMessage
		if conn != reader {
			for _, code := range []string{"WEBHOOK_EVENT", "PASSKEY_REQUEST", "PASSKEY_CONFIRMATION", "PASSKEY_ERROR"} {
				require.NoError(t, conn.ReadJSON(&frame))
				require.Equal(t, code, frame.Code)
			}
		}
		require.NoError(t, conn.ReadJSON(&frame))
		require.Equal(t, "message", frame.Message)
		if conn == basic {
			require.Equal(t, body, frame.Result)
		} else {
			require.Equal(t, map[string]any{"payload": map[string]any{"body": "hello"}}, frame.Result)
		}
	}
	require.Equal(t, "private", body["payload"].(map[string]any)["raw"])
	require.NoError(t, reader.WriteJSON(BroadcastMessage{Code: "FETCH_DEVICES", Result: "b"}))
	var reply struct{ Result []domainApp.DevicesResponse }
	require.NoError(t, reader.ReadJSON(&reply))
	require.Equal(t, []domainApp.DevicesResponse{{Device: "a"}}, reply.Result)

	close(changed)
	PublishEvent("a", "message", body)
	for _, conn := range []*websocket.Conn{reader, session, basic} {
		_, _, err := conn.ReadMessage()
		require.Error(t, err)
		require.NotErrorIs(t, err, os.ErrDeadlineExceeded)
	}
	waitForSockets(t, 0)
	// A rotation between the middleware check and the upgrade must also
	// refuse an already invalidated authorization.
	_, resp, err := websocket.DefaultDialer.Dial(endpoint+"read", nil)
	require.Error(t, err)
	require.NotNil(t, resp)
	resp.Body.Close()
	require.Equal(t, fiber.StatusForbidden, resp.StatusCode)
}

func TestWebsocketRejectsUntrustedOrigin(t *testing.T) {
	addr := websocketTestServer(t, nil)
	endpoint := "ws://" + addr + "/ws"
	dialer := websocket.Dialer{HandshakeTimeout: time.Second}
	var untrusted *websocket.Conn
	var resp *http.Response
	var err error
	deadline := time.Now().Add(2 * time.Second)
	for {
		untrusted, resp, err = dialer.Dial(endpoint, http.Header{"Origin": []string{"https://evil.example"}})
		if err == nil || resp != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if untrusted != nil {
		_ = untrusted.Close()
	}
	require.Error(t, err)
	require.NotNil(t, resp)
	require.Equal(t, fiber.StatusForbidden, resp.StatusCode)
	_ = resp.Body.Close()

	trustedOrigin := "http://" + addr
	conn, resp, err := dialer.Dial(endpoint, http.Header{"Origin": []string{trustedOrigin}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	require.NoError(t, err)
	require.NotNil(t, conn)

	// A TLS-terminating proxy forwards the dashboard's https origin over http.
	proxied, resp, err := dialer.Dial(endpoint, http.Header{"Origin": []string{"https://" + addr}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	require.NoError(t, err)
	require.NotNil(t, proxied)

	missing, resp, err := dialer.Dial(endpoint, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	require.NoError(t, err)
	require.NotNil(t, missing)

	// Each server handler must register and exit before the next test
	// changes the globals it reads.
	waitForSockets(t, 3)
	_ = conn.Close()
	_ = proxied.Close()
	_ = missing.Close()
	waitForSockets(t, 0)
}

type testDevices struct{}

func (testDevices) GetDevice(_ context.Context, id string) (*device.Device, error) {
	return &device.Device{ID: id}, nil
}

func TestDeviceEventsAndInventoryStayOnTheirSocket(t *testing.T) {
	endpoint := "ws://" + websocketTestServer(t, testDevices{}) + "/ws"
	_, resp, err := websocket.DefaultDialer.Dial(endpoint+"?device_id=b", http.Header{"X-Device-Id": []string{"a"}})
	require.Error(t, err)
	require.NotNil(t, resp)
	resp.Body.Close()
	require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	dial := func(id string) *websocket.Conn {
		conn, resp, err := websocket.DefaultDialer.Dial(endpoint+"?device_id="+id, nil)
		require.NoError(t, err)
		resp.Body.Close()
		t.Cleanup(func() { conn.Close() })
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
		return conn
	}
	t.Cleanup(func() { waitForSockets(t, 0) })
	a, b, empty := dial("a"), dial("b"), dial("")
	waitForSockets(t, 3)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	require.True(t, Publish(ctx, BroadcastMessage{Code: "UNSCOPED"}))
	require.True(t, Publish(ctx, BroadcastMessage{DeviceID: "a", Code: "PASSKEY_CONFIRMATION", Result: map[string]string{"code": "secret"}}))
	var prompt BroadcastMessage
	require.NoError(t, a.ReadJSON(&prompt))
	require.Equal(t, "PASSKEY_CONFIRMATION", prompt.Code)
	require.Equal(t, "secret", prompt.Result.(map[string]any)["code"])

	// Each reply follows all previously queued messages on its own connection.
	// Any leaked code or third-party inventory reply will be read here first.
	for _, check := range []struct {
		conn *websocket.Conn
		id   string
	}{{a, "a"}, {b, "b"}, {empty, ""}, {a, "a"}} {
		require.NoError(t, check.conn.WriteJSON(BroadcastMessage{Code: "FETCH_DEVICES"}))
		var reply struct {
			Code   string
			Result []domainApp.DevicesResponse
		}
		require.NoError(t, check.conn.ReadJSON(&reply))
		require.Equal(t, "LIST_DEVICES", reply.Code)
		if check.id == "" {
			require.Empty(t, reply.Result)
		} else {
			require.Equal(t, []domainApp.DevicesResponse{{Device: check.id}}, reply.Result)
		}
	}
}

func TestWebhookEventsReachOnlySubscribedSocketsOfTheSlot(t *testing.T) {
	endpoint := "ws://" + websocketTestServer(t, testDevices{}) + "/ws?device_id="
	dial := func(query string) *websocket.Conn {
		conn, resp, err := websocket.DefaultDialer.Dial(endpoint+query, nil)
		require.NoError(t, err)
		resp.Body.Close()
		t.Cleanup(func() { conn.Close() })
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
		return conn
	}
	t.Cleanup(func() { waitForSockets(t, 0) })
	messages, legacy, all, other := dial("a&events=presence,%20MESSAGE,"), dial("a"), dial("a&events=*"), dial("b&events=message")
	waitForSockets(t, 4)

	PublishEvent("", "message", nil)
	for _, event := range []string{"message", "message.ack"} {
		PublishEvent("a", event, map[string]any{"event": event})
	}
	broadcastMessage(BroadcastMessage{DeviceID: "a", Code: "LOGIN_SUCCESS"}, "")

	// FETCH_DEVICES is answered after everything already queued on that socket.
	for _, check := range []struct {
		conn *websocket.Conn
		want []string
	}{
		{messages, []string{"WEBHOOK_EVENT message", "LOGIN_SUCCESS", "LIST_DEVICES"}},
		{legacy, []string{"LOGIN_SUCCESS", "LIST_DEVICES"}},
		{all, []string{"WEBHOOK_EVENT message", "WEBHOOK_EVENT message.ack", "LOGIN_SUCCESS", "LIST_DEVICES"}},
		{other, []string{"LIST_DEVICES"}},
	} {
		require.NoError(t, check.conn.WriteJSON(BroadcastMessage{Code: "FETCH_DEVICES"}))
		var got []string
		for range check.want {
			var msg BroadcastMessage
			require.NoError(t, check.conn.ReadJSON(&msg))
			if msg.Code == "WEBHOOK_EVENT" {
				require.Equal(t, map[string]any{"event": msg.Message}, msg.Result)
				msg.Code += " " + msg.Message
			}
			got = append(got, msg.Code)
		}
		require.Equal(t, check.want, got)
	}
}
