package middleware

import (
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	sockets "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/websocket"
	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
)

// Browsers cannot set Authorization. Keep the legacy Basic query on socket
// upgrades only. Device API keys must never be sent in the request URL.
func WebsocketQueryAuth() fiber.Handler {
	return func(c fiber.Ctx) error {
		if !websocket.IsWebSocketUpgrade(c) {
			return c.Next()
		}
		switch canonicalRequestPath(c.Path(), config.AppBasePath) {
		case "/ws", "/call/audio", "/call/video":
		default:
			return c.Next()
		}
		q := c.Query("authorization")
		h := &c.Request().Header
		if strings.HasPrefix(q, deviceapi.Prefix) || len(c.Request().URI().QueryArgs().PeekMulti("authorization")) > 1 ||
			len(h.PeekAll(fiber.HeaderSecWebSocketProtocol)) > 1 {
			return deviceapi.Forbidden(c)
		}
		header := c.Get(fiber.HeaderAuthorization)
		// new WebSocket(url, ["gowa.device", key]). Remove the credential
		// before negotiation and send it through normal Bearer verification.
		offer := c.Get(fiber.HeaderSecWebSocketProtocol)
		protocol, key, _ := strings.Cut(offer, ",")
		if strings.TrimSpace(protocol) == sockets.DeviceProtocol || strings.Contains(offer, deviceapi.Prefix) {
			key = strings.TrimSpace(key)
			if header != "" || q != "" || strings.TrimSpace(protocol) != sockets.DeviceProtocol ||
				!strings.HasPrefix(key, deviceapi.Prefix) || strings.Contains(key, ",") {
				return deviceapi.Forbidden(c)
			}
			h.Set(fiber.HeaderAuthorization, "Bearer "+key)
			h.Set(fiber.HeaderSecWebSocketProtocol, sockets.DeviceProtocol)
			return c.Next()
		}
		if q == "" {
			return c.Next()
		}
		if header != "" {
			scheme, _, _ := strings.Cut(header, " ")
			if !strings.EqualFold(scheme, "Basic") {
				return deviceapi.Forbidden(c)
			}
			return c.Next() // Preserve browser-supplied Basic credentials.
		}
		// fasthttp decodes '+' as space. Base64 never contains spaces.
		h.Set(fiber.HeaderAuthorization, "Basic "+strings.ReplaceAll(q, " ", "+"))
		return c.Next()
	}
}
