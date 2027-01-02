package websocket

import (
	"context"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
)

func RegisterCallAudio(app fiber.Router, service call.ICallUsecase) {
	app.Get("/call/audio", callSocket(service.OpenCallAudio, false))
}

func RegisterCallVideo(app fiber.Router, service call.ICallUsecase) {
	app.Get("/call/video", callSocket(service.OpenCallVideo, true))
}

type openStream func(context.Context, string, string) (*call.MediaStream, error)

func callSocket(open openStream, video bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		if !websocket.IsWebSocketUpgrade(c) {
			return c.SendStatus(fiber.StatusUpgradeRequired)
		}
		access, _ := c.Locals(accessKey{}).(socketAccess)
		resolved, _ := c.Locals("device_id").(string)
		selected := c.Query("device_id")
		if access.keyed && (resolved == "" || (selected != "" && selected != resolved)) {
			return socketDenied(c)
		}
		if resolved == "" || (!access.keyed && resolved != selected) || c.Query("call_id") == "" {
			return c.SendStatus(fiber.StatusBadRequest)
		}

		// The request timeout ends when Fiber hands the connection to the upgrader.
		ctx := context.WithoutCancel(c.Context())
		return access.upgrade(c, func(conn *websocket.Conn) {
			conn.SetReadLimit(128)
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			kind, token, err := conn.ReadMessage()
			if err != nil || access.expired() || kind != websocket.TextMessage || len(token) == 0 || len(token) > 128 {
				return
			}
			stream, err := open(ctx, conn.Query("call_id"), string(token))
			if err != nil {
				_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "Media unavailable"), time.Now().Add(time.Second))
				return
			}
			access.serveCallStream(conn, stream, video)
		})
	}
}

// Only the writer touches outgoing frames. Closing either side unblocks the
// other one before Fiber releases the connection.
func (a socketAccess) serveCallStream(conn *websocket.Conn, stream *call.MediaStream, video bool) {
	var ping <-chan time.Time
	if video {
		// Pausing the camera is valid. Check the transport independently.
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		ping = ticker.C
		conn.SetReadLimit(1 + wire.MaxVideoBytes)
		conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(30 * time.Second)) })
	} else {
		conn.SetReadLimit(call.AudioFrameBytes)
	}
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer conn.Close()
		write := func(kind int, data []byte) error {
			if a.expired() {
				return context.Canceled
			}
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			return conn.WriteMessage(kind, data)
		}
		if write(websocket.TextMessage, []byte("ready")) != nil {
			return
		}
		for {
			select {
			case <-stream.Done:
				return
			case <-ping:
				if write(websocket.PingMessage, nil) != nil {
					return
				}
			case <-stream.Keyframe:
				if write(websocket.TextMessage, []byte("keyframe")) != nil {
					return
				}
			case data := <-stream.Receive:
				if write(websocket.BinaryMessage, data) != nil {
					return
				}
			}
		}
	}()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		kind, data, err := conn.ReadMessage()
		if a.expired() {
			break
		}
		if err == nil && video && kind == websocket.TextMessage && string(data) == "keyframe" {
			// The browser lost its decoder state and needs an IDR from the peer.
			stream.RequestKeyframe()
			continue
		}
		if err != nil || kind != websocket.BinaryMessage {
			break
		}
		if video {
			if len(data) < 2 || !wire.ValidVideo(data[1:], int(data[0])) {
				break
			}
		} else if len(data) != call.AudioFrameBytes {
			break
		}
		stream.Send(data)
	}
	_ = conn.Close()
	stream.Close()
	<-writerDone
}
