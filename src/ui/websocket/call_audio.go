package websocket

import (
	"context"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
)

func RegisterCallAudio(app fiber.Router, service call.ICallUsecase) {
	app.Get("/call/audio", func(c fiber.Ctx) error {
		if !websocket.IsWebSocketUpgrade(c) {
			return c.SendStatus(fiber.StatusUpgradeRequired)
		}
		resolved, _ := c.Locals("device_id").(string)
		if resolved == "" || resolved != c.Query("device_id") || c.Query("call_id") == "" {
			return c.SendStatus(fiber.StatusBadRequest)
		}

		// The request timeout ends when Fiber hands the connection to the upgrader.
		ctx := context.WithoutCancel(c.Context())
		return upgrade(c, func(conn *websocket.Conn) {
			conn.SetReadLimit(call.AudioFrameBytes)
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			kind, token, err := conn.ReadMessage()
			if err != nil || kind != websocket.TextMessage || len(token) == 0 || len(token) > 128 {
				return
			}
			stream, err := service.OpenCallAudio(ctx, conn.Query("call_id"), string(token))
			if err != nil {
				_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "Audio unavailable"), time.Now().Add(time.Second))
				return
			}
			serveAudio(conn, stream)
		})
	})
}

// Only the writer touches outgoing frames. Closing either side unblocks the
// other one before Fiber releases the connection.
func serveAudio(conn *websocket.Conn, stream *call.AudioStream) {
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer conn.Close()
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if conn.WriteMessage(websocket.TextMessage, []byte("ready")) != nil {
			return
		}
		for {
			select {
			case <-stream.Done:
				return
			case pcm := <-stream.Receive:
				_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if conn.WriteMessage(websocket.BinaryMessage, pcm) != nil {
					return
				}
			}
		}
	}()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		kind, pcm, err := conn.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage || len(pcm) != call.AudioFrameBytes {
			break
		}
		stream.Send(pcm)
	}
	_ = conn.Close()
	stream.Close()
	<-writerDone
}
