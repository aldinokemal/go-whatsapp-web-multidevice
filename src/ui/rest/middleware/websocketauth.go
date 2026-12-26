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
		scheme, _, _ := strings.Cut(header, " ")
		// Only the protocol name may be echoed to the browser.
		offer := c.Get(fiber.HeaderSecWebSocketProtocol)
		protocol, key, _ := strings.Cut(offer, ",")
		deviceOffer := strings.TrimSpace(protocol) == sockets.DeviceProtocol
		if deviceOffer || strings.Contains(offer, deviceapi.Prefix) {
			key = strings.TrimSpace(key)
			// A browser may attach cached Basic credentials automatically.
			// The explicit key replaces them, even when verification fails.
			if len(h.PeekAll(fiber.HeaderAuthorization)) > 1 || (header != "" && !strings.EqualFold(scheme, "Basic")) ||
				q != "" || !deviceOffer ||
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
