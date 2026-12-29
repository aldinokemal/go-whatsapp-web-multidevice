package websocket

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
)

// DeviceProtocol is the only protocol we negotiate from a browser's offer.
const DeviceProtocol = "gowa.device"

type accessKey struct{}

type socketAccess struct {
	keyed, session bool
	invalidated    <-chan struct{}
}

// SetAccess carries the authorization decision made before the upgrade. A
// change to the slot's key also invalidates pre-existing Basic Auth sockets.
func SetAccess(c fiber.Ctx, keyed, session bool, invalidated <-chan struct{}) {
	c.Locals(accessKey{}, socketAccess{keyed, session, invalidated})
}

func (a socketAccess) expired() bool {
	select {
	case <-a.invalidated:
		return true
	default:
		return false
	}
}

func socketDenied(c fiber.Ctx) error {
	return c.Status(fiber.StatusForbidden).JSON(utils.ResponseData{
		Status: fiber.StatusForbidden, Code: "ACCESS_DENIED", Message: "Access denied",
	})
}

// wsConn is the subset of a websocket connection the hub writes to. Tests
// substitute a fake so a stalled client can be observed without a network.
type wsConn interface {
	WriteMessage(messageType int, data []byte) error
	SetWriteDeadline(t time.Time) error
	Close() error
}

type subscriber struct {
	deviceID string
	access   socketAccess
	events   []string // webhook event names requested with ?events=, "*" for all
	conn     wsConn
	send     chan []byte
	mu       sync.Mutex
	closed   bool
	once     sync.Once
	done     chan struct{} // closed when writeLoop returns
}

// clientQueueSize bounds how many messages may wait for one client. A full
// queue disconnects that client instead of stalling the hub.
var clientQueueSize = 16

// eventQueueSize replaces it for sockets subscribed to webhook events, which
// arrive far more often than device codes.
const eventQueueSize = 256

// writeTimeout is the deadline for a single client write. A client that
// stops reading is disconnected when the deadline passes.
var writeTimeout = 10 * time.Second

func newSubscriber(conn wsConn, events []string) *subscriber {
	size := clientQueueSize
	if len(events) > 0 {
		size = eventQueueSize
	}
	if size < 1 {
		size = 1
	}
	return &subscriber{conn: conn, events: events, send: make(chan []byte, size), done: make(chan struct{})}
}

// trySend enqueues payload without blocking. A full or closed queue reports
// failure so the caller can drop the slow client.
func (s *subscriber) trySend(payload []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.access.expired() {
		return false
	}
	select {
	case s.send <- payload:
		return true
	default:
		return false
	}
}

func (s *subscriber) failSlow() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.send)
	}
	s.mu.Unlock()
	s.closeConn()
}

func (s *subscriber) closeConn() {
	s.once.Do(func() {
		_ = s.conn.Close()
	})
}

func (s *subscriber) writeLoop() {
	defer close(s.done)
	defer func() {
		s.failSlow()
		Unregister <- s
	}()
	for payload := range s.send {
		if s.access.expired() {
			return
		}
		timeout := writeTimeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		if err := s.conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
			logrus.Println("write deadline error:", err)
			return
		}
		if err := s.conn.WriteMessage(websocket.TextMessage, payload); err != nil {
			logrus.Println("write error:", err)
			return
		}
	}
}

type BroadcastMessage struct {
	DeviceID string `json:"-"` // server-side routing only
	Code     string `json:"code"`
	Message  string `json:"message"`
	Result   any    `json:"result"`
}

var (
	clients    = make(map[*subscriber]struct{})
	clientsMu  sync.Mutex
	Register   = make(chan *subscriber)
	Broadcast  = make(chan BroadcastMessage)
	Unregister = make(chan *subscriber)
)

// Publish delivers message to the hub or returns false when ctx ends first.
// A full per-client queue cannot block this send: the hub drops that client
// and keeps broadcasting to the others.
func Publish(ctx context.Context, message BroadcastMessage) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case Broadcast <- message:
		return true
	case <-ctx.Done():
		return false
	}
}

func handleRegister(sub *subscriber) {
	clientsMu.Lock()
	clients[sub] = struct{}{}
	clientsMu.Unlock()
	go sub.writeLoop()
	logrus.Println("connection registered")
}

func handleUnregister(sub *subscriber) {
	clientsMu.Lock()
	delete(clients, sub)
	clientsMu.Unlock()
	logrus.Println("connection unregistered")
}

// PublishEvent serializes the shared webhook body before returning. Only
// queue writes happen here. Each socket handles its own network writes.
func PublishEvent(deviceID, event string, body map[string]any) {
	if event == "" {
		return
	}
	broadcastMessage(BroadcastMessage{DeviceID: deviceID, Code: "WEBHOOK_EVENT", Message: event, Result: body}, event)
}

func broadcastMessage(message BroadcastMessage, event string) {
	// An absent device selection is never a wildcard, even for legacy clients.
	if message.DeviceID == "" {
		return
	}
	clientsMu.Lock()
	var subs []*subscriber
	for sub := range clients {
		if sub.deviceID != message.DeviceID || sub.access.expired() {
			continue
		}
		// Passkey notifications are regular frames, independent of ?events=.
		if sub.access.keyed && !sub.access.session && (event == "device.qr" || strings.HasPrefix(message.Code, "PASSKEY_")) {
			continue
		}
		if event == "" || slices.Contains(sub.events, event) || slices.Contains(sub.events, "*") {
			subs = append(subs, sub)
		}
	}
	clientsMu.Unlock()
	if len(subs) == 0 {
		return
	}

	marshalMessage, err := json.Marshal(message)
	if err != nil {
		logrus.Warnf("Failed to marshal websocket frame %s for device %s", message.Code, message.DeviceID)
		return
	}

	// Raw WhatsApp messages contain media keys. Keep the original webhook
	// untouched and serialize the filtered version at most once per broadcast.
	var filtered []byte
	for _, sub := range subs {
		data := marshalMessage
		if sub.access.keyed && event != "" {
			if filtered == nil {
				filtered, err = withoutRawMessage(message, marshalMessage)
				if err != nil {
					return
				}
			}
			data = filtered
		}
		if sub.trySend(data) {
			continue
		}
		logrus.Println("disconnecting slow websocket client")
		go sub.failSlow()
	}
}

func withoutRawMessage(message BroadcastMessage, original []byte) ([]byte, error) {
	body, _ := message.Result.(map[string]any)
	payload, _ := body["payload"].(map[string]any)
	if _, raw := payload["raw"]; !raw {
		return original, nil
	}
	body, payload = maps.Clone(body), maps.Clone(payload)
	delete(payload, "raw")
	body["payload"] = payload
	message.Result = body
	return json.Marshal(message)
}

func RunHub() {
	for {
		select {
		case conn := <-Register:
			handleRegister(conn)

		case conn := <-Unregister:
			handleUnregister(conn)

		case message := <-Broadcast:
			broadcastMessage(message, "")
		}
	}
}

type deviceReader interface {
	GetDevice(context.Context, string) (*device.Device, error)
}

// FETCH_DEVICES replies to the requester only. GET /devices has the full inventory.
func (s *subscriber) replyDevices(service deviceReader) bool {
	devices := []domainApp.DevicesResponse{}
	if s.deviceID != "" {
		slot, err := service.GetDevice(context.Background(), s.deviceID)
		if err != nil || slot == nil || slot.ID != s.deviceID {
			return false
		}
		devices = append(devices, domainApp.DevicesResponse{
			Name: cmp.Or(slot.DisplayName, slot.PhoneNumber), Device: slot.ID, JID: slot.JID,
		})
	}
	reply, err := json.Marshal(BroadcastMessage{Code: "LIST_DEVICES", Message: "Device found", Result: devices})
	return err == nil && s.trySend(reply)
}

func RegisterRoutes(app fiber.Router, service deviceReader) {
	app.Use("/ws", func(c fiber.Ctx) error {
		if websocket.IsWebSocketUpgrade(c) {
			return c.Next()
		}
		return c.SendStatus(fiber.StatusUpgradeRequired)
	})

	app.Get("/ws", func(c fiber.Ctx) error {
		// A header or JID alias may have resolved to a different slot. Never
		// subscribe a socket to a device the middleware did not select.
		access, _ := c.Locals(accessKey{}).(socketAccess)
		selected := c.Query("device_id")
		resolved, ok := c.Locals("device_id").(string)
		if access.keyed {
			if resolved == "" || (selected != "" && selected != resolved) {
				return socketDenied(c)
			}
			selected = resolved
		} else if ok && selected != "" && selected != resolved {
			return c.SendStatus(fiber.StatusBadRequest)
		}
		selected = strings.Clone(selected)
		return access.upgrade(c, func(conn *websocket.Conn) {
			var events []string
			for _, event := range strings.Split(conn.Query("events"), ",") {
				if event = strings.ToLower(strings.TrimSpace(event)); event != "" {
					events = append(events, event)
				}
			}
			sub := newSubscriber(conn, events)
			sub.deviceID, sub.access = selected, access
			defer func() {
				sub.failSlow()
				// The adapter recycles conn once this handler returns, so the
				// writer must stop first. failSlow closed the socket, which
				// ends a pending write.
				<-sub.done
				Unregister <- sub
			}()

			Register <- sub

			for {
				messageType, message, err := conn.ReadMessage()
				if err != nil {
					if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
						logrus.Println("read error:", err)
					}
					return
				}

				if messageType == websocket.TextMessage {
					var messageData BroadcastMessage
					if err := json.Unmarshal(message, &messageData); err != nil {
						logrus.Println("unmarshal error:", err)
						return
					}

					if messageData.Code == "FETCH_DEVICES" && !sub.replyDevices(service) {
						return
					}
				} else {
					logrus.Println("unsupported message type:", messageType)
				}
			}
		})
	})
}

// Share the browser origin policy across control and audio sockets.
func (a socketAccess) upgrade(c fiber.Ctx, handler func(*websocket.Conn)) error {
	if a.expired() {
		return socketDenied(c)
	}
	// Reject before the upgrade so an untrusted browser never joins the hub.
	// The upgrader repeats the same allowlist, and non-browser clients that
	// omit Origin stay allowed.
	if !config.BrowserSourceAllowed(c.Host(), c.Get(fiber.HeaderOrigin), c.Get(fiber.HeaderReferer), c.Get("Sec-Fetch-Site")) {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"code":    "CROSS_SITE_REQUEST_BLOCKED",
			"message": "browser request origin is not allowed",
		})
	}
	origins := config.TrustedBrowserOrigins(c.Host())
	if len(origins) == 0 {
		// An empty list makes the adapter allow every origin.
		origins = []string{"http://127.0.0.1"}
	}
	return websocket.New(func(conn *websocket.Conn) {
		defer conn.Close()
		if a.invalidated != nil {
			// Interrupt a blocked read or write, including the first call-token
			// frame. Stop the watcher before returning the connection.
			stop, done := make(chan struct{}), make(chan struct{})
			defer func() { close(stop); <-done }()
			go func() {
				defer close(done)
				select {
				case <-a.invalidated:
					_ = conn.Close()
				case <-stop:
				}
			}()
		}
		handler(conn)
	}, websocket.Config{
		Subprotocols:     []string{DeviceProtocol},
		Origins:          origins,
		AllowEmptyOrigin: true,
	})(c)
}
