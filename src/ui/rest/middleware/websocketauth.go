package middleware

import (
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
)

// Browser clients cannot set Authorization. Accept query credentials only
// on the three socket upgrades, before the normal authentication middleware.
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
		args := c.Request().URI().QueryArgs()
		if len(args.PeekMulti("authorization")) > 1 {
			return deviceapi.Forbidden(c)
		}
		q := c.Query("authorization")
		if q == "" {
			return c.Next()
		}
		isKey := strings.HasPrefix(q, deviceapi.Prefix)
		if header := c.Get(fiber.HeaderAuthorization); header != "" {
			scheme, _, _ := strings.Cut(header, " ")
			if isKey || !strings.EqualFold(scheme, "Basic") {
				return deviceapi.Forbidden(c)
			}
			return c.Next() // Preserve browser-supplied Basic credentials.
		}
		if isKey {
			c.Request().Header.Set(fiber.HeaderAuthorization, "Bearer "+q)
		} else {
			// fasthttp decodes '+' as space. Base64 never contains spaces.
			c.Request().Header.Set(fiber.HeaderAuthorization, "Basic "+strings.ReplaceAll(q, " ", "+"))
		}
		return c.Next()
	}
}
