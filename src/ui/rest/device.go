package rest

import (
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/gofiber/fiber/v3"
	"go.mau.fi/whatsmeow/types"
)

type Device struct {
	Service device.IDeviceUsecase
}

func InitRestDevice(app fiber.Router, service device.IDeviceUsecase) Device {
	rest := Device{Service: service}

	app.Get("/devices", rest.ListDevices)
	app.Post("/devices", rest.AddDevice)

	app.Get("/devices/:device_id", authorizeDevicePath, rest.GetDevice)
	app.Delete("/devices/:device_id", rest.RemoveDevice)

	app.Get("/devices/:device_id/login", authorizeDevicePath, rest.LoginDevice)
	app.Post("/devices/:device_id/login/code", authorizeDevicePath, rest.LoginDeviceWithCode)
	app.Post("/devices/:device_id/logout", authorizeDevicePath, rest.LogoutDevice)
	app.Post("/devices/:device_id/reconnect", authorizeDevicePath, rest.ReconnectDevice)
	app.Get("/devices/:device_id/status", authorizeDevicePath, rest.Status)
	app.Get("/devices/:device_id/passkey", authorizeDevicePath, rest.PasskeyChallenge)
	app.Post("/devices/:device_id/passkey/response", authorizeDevicePath, rest.PasskeyResponse)
	app.Post("/devices/:device_id/passkey/confirm", authorizeDevicePath, rest.PasskeyConfirm)
	app.Patch("/devices/:device_id/webhook", rest.UpdateDeviceWebhook)
	app.Get("/devices/:device_id/webhook", rest.GetDeviceWebhook)
	app.Get("/devices/:device_id/proxy", rest.GetDeviceProxy)
	app.Put("/devices/:device_id/proxy", rest.SetDeviceProxy)
	app.Post("/devices/:device_id/proxy/check", rest.CheckDeviceProxy)

	return rest
}

func authorizeDevicePath(c fiber.Ctx) error {
	return deviceapi.CheckPath(c, pathDeviceID(c))
}

func InitDeviceAPI(app fiber.Router, keys *deviceapi.Policy, enabled bool) {
	keyHandler := func(rotate bool) fiber.Handler {
		return func(c fiber.Ctx) error {
			if !enabled {
				return c.Status(403).JSON(utils.ResponseData{Status: 403, Code: "DEVICE_API_NOT_CONFIGURED", Message: "Device API requires APP_BASIC_AUTH and APP_STATICS_REQUIRE_AUTH=true"})
			}
			return keys.ChangeKey(c, pathDeviceID(c), rotate)
		}
	}
	app.Post("/devices/:device_id/api-key", keyHandler(false))
	app.Post("/devices/:device_id/api-key/rotate", keyHandler(true))
	app.Delete("/devices/:device_id/api-key", keyHandler(false))
}

func (handler *Device) ListDevices(c fiber.Ctx) error {
	devices, err := handler.Service.ListDevices(c.Context(), pageRequest(c))
	utils.PanicIfNeeded(err)

	// The v10.2 Go SDK rejects unknown fields in paged results. Only expose
	// sender references to callers that explicitly request them for Blast.
	if c.Query("include_sender_ref") != "true" {
		devices.Data = slices.Clone(devices.Data)
		for i := range devices.Data {
			devices.Data[i].SenderRef = ""
		}
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "List devices",
		Results: devices,
	})
}

func (handler *Device) GetDevice(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	device, err := handler.Service.GetDevice(c.Context(), deviceID)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Device info",
		Results: device,
	})
}

func (handler *Device) AddDevice(c fiber.Ctx) error {
	var req device.AddRequest
	utils.PanicIfNeeded(c.Bind().Body(&req))
	device, err := handler.Service.AddDevice(c.Context(), req)
	utils.PanicIfNeeded(err)

	result := map[string]any{
		"id":           device.ID,
		"display_name": device.DisplayName,
		"jid":          device.JID,
		"state":        device.State,
		"created_at":   device.CreatedAt,
	}
	if req.DeviceWebhookConfig != nil {
		maps.Copy(result, webhookFields(req.DeviceWebhookConfig))
	}
	if device.ProxyURL != "" {
		result["proxy_url"] = device.ProxyURL
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Device added",
		Results: result,
	})
}

func (handler *Device) RemoveDevice(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	slotID := deviceapi.SlotID(c.Context(), deviceID)
	err := handler.Service.RemoveDevice(c.Context(), deviceID)
	utils.PanicIfNeeded(err)
	deviceapi.Invalidate(c.Context(), slotID)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Device removed",
		Results: nil,
	})
}

func (handler *Device) LoginDevice(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	response, err := handler.Service.LoginDevice(c.Context(), deviceID)
	utils.PanicIfNeeded(err)
	link := fmt.Sprintf("%s://%s%s/%s", c.Scheme(), c.Host(), config.AppBasePath, response.ImagePath)
	if deviceapi.Active(c.Context()) {
		// A shared /statics URL cannot authorize the requesting slot.
		image, err := os.ReadFile(response.ImagePath)
		if err != nil {
			return deviceapi.Unavailable(c)
		}
		link = "data:image/png;base64," + base64.StdEncoding.EncodeToString(image)
		c.Set(fiber.HeaderCacheControl, "no-store")
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Login success",
		Results: map[string]any{
			"device_id":   deviceID,
			"qr_link":     link,
			"qr_duration": int(response.Duration.Seconds()),
		},
	})
}

func (handler *Device) LoginDeviceWithCode(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	var req struct {
		Phone string `json:"phone" form:"phone"`
	}
	if len(c.Body()) > 0 {
		utils.PanicIfNeeded(c.Bind().Body(&req))
	} else {
		// Clients predating the login_code_body capability use a query parameter.
		req.Phone = strings.Clone(c.Query("phone"))
	}
	code, err := handler.Service.LoginDeviceWithCode(c.Context(), deviceID, req.Phone)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Login with code started",
		Results: map[string]any{
			"device_id": deviceID,
			"pair_code": code,
		},
	})
}

func (handler *Device) LogoutDevice(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	err := handler.Service.LogoutDevice(c.Context(), deviceID)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Logout requested",
		Results: map[string]any{"device_id": deviceID},
	})
}

func (handler *Device) ReconnectDevice(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	err := handler.Service.ReconnectDevice(c.Context(), deviceID)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Reconnect requested",
		Results: map[string]any{"device_id": deviceID},
	})
}

func (handler *Device) Status(c fiber.Ctx) error {
	status, err := handler.Service.GetStatus(c.Context(), pathDeviceID(c))
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Device status",
		Results: status,
	})
}

func (handler *Device) PasskeyChallenge(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	response, err := handler.Service.PasskeyChallenge(c.Context(), deviceID)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Passkey pairing status",
		Results: map[string]any{
			"device_id":       deviceID,
			"status":          response.Status,
			"challenge":       response.Challenge,
			"code":            response.Code,
			"skip_handoff_ux": response.SkipHandoffUX,
		},
	})
}

func (handler *Device) PasskeyResponse(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	var assertion types.WebAuthnResponse
	if err := c.Bind().Body(&assertion); err != nil {
		return utils.ResponseError(c, "Invalid WebAuthn assertion payload")
	}
	utils.PanicIfNeeded(handler.Service.PasskeyResponse(c.Context(), deviceID, &assertion))

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Passkey response sent",
		Results: map[string]any{"device_id": deviceID},
	})
}

func (handler *Device) PasskeyConfirm(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	utils.PanicIfNeeded(handler.Service.PasskeyConfirm(c.Context(), deviceID))

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Passkey pairing confirmed",
		Results: map[string]any{"device_id": deviceID},
	})
}

// Webhook credentials are write-only on every management route.
func webhookFields(cfg *chatstorage.DeviceWebhookConfig) map[string]any {
	if cfg == nil {
		cfg = &chatstorage.DeviceWebhookConfig{}
	}
	url := ""
	if cfg.WebhookURL != nil {
		url = *cfg.WebhookURL
	}
	return map[string]any{
		"webhook_url":                  url,
		"webhook_secret_set":           cfg.WebhookSecret != "",
		"webhook_headers_set":          len(cfg.WebhookHeaders) > 0,
		"webhook_events":               cfg.WebhookEvents,
		"webhook_insecure_skip_verify": cfg.WebhookInsecureSkipVerify,
	}
}

func (handler *Device) UpdateDeviceWebhook(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	var patch chatstorage.DeviceWebhookPatch
	utils.PanicIfNeeded(c.Bind().Body(&patch))
	cfg, err := handler.Service.PatchDeviceWebhookConfig(c.Context(), deviceID, patch)
	utils.PanicIfNeeded(err)
	result := webhookFields(cfg)
	result["device_id"] = deviceID
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Device webhook updated", Results: result})
}

func (handler *Device) GetDeviceWebhook(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	cfg, err := handler.Service.GetDeviceWebhookConfig(c.Context(), deviceID)
	utils.PanicIfNeeded(err)
	result := webhookFields(cfg)
	result["device_id"] = deviceID
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Device webhook retrieved", Results: result})
}

// GetDeviceProxy handles GET /devices/:device_id/proxy.
func (handler *Device) GetDeviceProxy(c fiber.Ctx) error {
	settings, err := handler.Service.GetDeviceProxy(c.Context(), pathDeviceID(c))
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Device proxy retrieved", Results: settings})
}

// SetDeviceProxy handles PUT /devices/:device_id/proxy. An empty proxy_url
// returns the device to WHATSAPP_PROXY.
func (handler *Device) SetDeviceProxy(c fiber.Ctx) error {
	var req struct {
		ProxyURL *string `json:"proxy_url"`
	}
	if err := c.Bind().Body(&req); err != nil || req.ProxyURL == nil {
		return utils.ResponseError(c, "proxy_url is required; send an empty string to use the global proxy")
	}
	settings, err := handler.Service.SetDeviceProxy(c.Context(), pathDeviceID(c), *req.ProxyURL)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Device proxy updated", Results: settings})
}

// CheckDeviceProxy handles POST /devices/:device_id/proxy/check. Without a
// body it checks the device's current proxy.
func (handler *Device) CheckDeviceProxy(c fiber.Ctx) error {
	var req struct {
		ProxyURL string `json:"proxy_url"`
	}
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&req); err != nil {
			return utils.ResponseError(c, "Invalid request body")
		}
	}
	result, err := handler.Service.CheckDeviceProxy(c.Context(), pathDeviceID(c), req.ProxyURL)
	utils.PanicIfNeeded(err)
	message := "Proxy reaches WhatsApp"
	if !result.Reachable {
		message = "Proxy cannot reach WhatsApp"
	}
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: message, Results: result})
}
