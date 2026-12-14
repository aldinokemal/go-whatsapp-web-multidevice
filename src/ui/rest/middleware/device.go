package middleware

import (
	"net/url"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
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
		decode := url.QueryUnescape
		if isBlastRequest(c) {
			decode = url.PathUnescape
		}
		if decoded, err := decode(deviceID); err == nil {
			deviceID = decoded
		}
		if deviceID == "" {
			deviceID = c.Query("device_id")
		}

		instance, resolvedID, err := dm.ResolveDevice(deviceID)
		if err != nil {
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

		c.Locals("device_id", resolvedID)
		c.SetContext(whatsapp.ContextWithDevice(c.Context(), instance))
		return c.Next()
	}
}
