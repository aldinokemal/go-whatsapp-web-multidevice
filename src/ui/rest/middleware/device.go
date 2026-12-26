package middleware

import (
	"net/url"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/websocket"
	ws "github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
)

const DeviceIDHeader = "X-Device-Id"

// Only the new Blast routes use the stricter header contract.
func isBlastRequest(c fiber.Ctx) bool {
	path := canonicalRequestPath(c.Path(), config.AppBasePath)
	return path == "/send/blasts" || strings.HasPrefix(path, "/send/blasts/")
}

// DeviceMiddleware fetches a device instance by header (preferred) or query param
// and injects it into the context. It falls back to the default/only device for single-device mode.
func DeviceMiddleware(dm *whatsapp.DeviceManager) fiber.Handler {
	return func(c fiber.Ctx) error {
		// Allow non-device-scoped public endpoints (e.g., landing page) to pass through.
		path := strings.TrimSpace(c.Path())
		if path == "/" || path == "" || path == config.AppBasePath || path == config.AppBasePath+"/" {
			return c.Next()
		}

		if dm == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(utils.ResponseData{
				Status:  fiber.StatusServiceUnavailable,
				Code:    "DEVICE_MANAGER_UNAVAILABLE",
				Message: "Device manager is not initialized",
				Results: nil,
			})
		}

		// Existing clients form-encode spaces as '+'. Blast treats '+' literally
		// like /devices/:device_id. Decode once, never try a different slot.
		deviceID := c.Get(DeviceIDHeader)
		grant, keyed := deviceapi.Grant(c.Context())
		decode := url.QueryUnescape
		if isBlastRequest(c) {
			decode = url.PathUnescape
		}
		if decoded, err := decode(deviceID); err == nil {
			deviceID = decoded
		} else if keyed {
			return deviceapi.Forbidden(c)
		}
		if deviceID == "" {
			deviceID = c.Query("device_id")
		}
		if keyed && deviceID == "" {
			deviceID = grant.Devices[0]
		}

		instance, resolvedID, err := dm.ResolveDevice(deviceID)
		if err != nil {
			if keyed {
				return deviceapi.Forbidden(c)
			}
			// ResolveDevice returns an ID when provided but missing; use it for payload clarity.
			if resolvedID != "" {
				return c.Status(fiber.StatusNotFound).JSON(utils.ResponseData{
					Status:  fiber.StatusNotFound,
					Code:    "DEVICE_NOT_FOUND",
					Message: "device not found; create a device first from /devices or provide a valid X-Device-Id",
					Results: map[string]string{"device_id": resolvedID},
				})
			}

			return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
				Status:  fiber.StatusBadRequest,
				Code:    "DEVICE_ID_REQUIRED",
				Message: "device_id is required via X-Device-Id header or device_id query",
				Results: nil,
			})
		}

		if keyed && (len(c.Request().Header.PeekAll(DeviceIDHeader)) > 1 ||
			len(c.Request().URI().QueryArgs().PeekMulti("device_id")) > 1) {
			return deviceapi.Forbidden(c)
		}
		if q := c.Query("device_id"); q != "" && q != deviceID && deviceapi.Active(c.Context()) {
			other, _, err := dm.ResolveDevice(q)
			if err != nil || other != instance {
				return deviceapi.Forbidden(c)
			}
		}
		if ws.IsWebSocketUpgrade(c) {
			if keyed && c.Query("device_id") != "" {
				// Any header/query disagreement was rejected above. Pass the
				// canonical slot to the socket's exact-match check, even for a JID.
				c.Request().URI().QueryArgs().Set("device_id", instance.ID())
			}
			websocket.SetAccess(c, keyed, grant.Allows(oauth.ScopeSession), instance.WatchSockets())
		}
		if err := deviceapi.CheckDevice(c.Context(), instance); err != nil {
			return deviceapi.Refuse(c, err)
		}
		c.Locals("device_id", resolvedID)
		c.SetContext(deviceapi.Bind(c.Context(), instance))
		return c.Next()
	}
}
