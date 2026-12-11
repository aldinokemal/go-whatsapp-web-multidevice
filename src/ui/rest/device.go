package rest

import (
	"fmt"
	"go.mau.fi/whatsmeow/types"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/gofiber/fiber/v3"
	"github.com/sirupsen/logrus"
)

type Device struct {
	Service device.IDeviceUsecase
}

func InitRestDevice(app fiber.Router, service device.IDeviceUsecase) Device {
	rest := Device{Service: service}

	app.Get("/devices", rest.ListDevices)
	app.Post("/devices", rest.AddDevice)

	app.Get("/devices/:device_id", rest.GetDevice)
	app.Delete("/devices/:device_id", rest.RemoveDevice)

	app.Get("/devices/:device_id/login", rest.LoginDevice)
	app.Post("/devices/:device_id/login/code", rest.LoginDeviceWithCode)
	app.Post("/devices/:device_id/logout", rest.LogoutDevice)
	app.Post("/devices/:device_id/reconnect", rest.ReconnectDevice)
	app.Get("/devices/:device_id/status", rest.Status)
	app.Get("/devices/:device_id/passkey", rest.PasskeyChallenge)
	app.Post("/devices/:device_id/passkey/response", rest.PasskeyResponse)
	app.Post("/devices/:device_id/passkey/confirm", rest.PasskeyConfirm)
	app.Patch("/devices/:device_id/webhook", rest.UpdateDeviceWebhook)
	app.Get("/devices/:device_id/webhook", rest.GetDeviceWebhook)
	app.Get("/devices/:device_id/proxy", rest.GetDeviceProxy)
	app.Put("/devices/:device_id/proxy", rest.SetDeviceProxy)
	app.Post("/devices/:device_id/proxy/check", rest.CheckDeviceProxy)

	return rest
}

func (handler *Device) ListDevices(c fiber.Ctx) error {
	devices, err := handler.Service.ListDevices(c.Context(), pageRequest(c))
	utils.PanicIfNeeded(err)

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
	var req struct {
		DeviceID                  string            `json:"device_id"`
		WebhookURL                string            `json:"webhook_url"`
		WebhookSecret             string            `json:"webhook_secret"`
		WebhookEvents             string            `json:"webhook_events"`
		WebhookInsecureSkipVerify bool              `json:"webhook_insecure_skip_verify"`
		WebhookHeaders            map[string]string `json:"webhook_headers"`
		ProxyURL                  string            `json:"proxy_url"`
	}

	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "Invalid request body",
			Results: nil,
		})
	}

	var webhook *chatstorage.DeviceWebhookConfig
	if req.WebhookURL != "" || req.WebhookSecret != "" || req.WebhookEvents != "" || req.WebhookInsecureSkipVerify || len(req.WebhookHeaders) > 0 {
		webhook = &chatstorage.DeviceWebhookConfig{
			WebhookURL:                &req.WebhookURL,
			WebhookSecret:             req.WebhookSecret,
			WebhookEvents:             req.WebhookEvents,
			WebhookInsecureSkipVerify: req.WebhookInsecureSkipVerify,
			WebhookHeaders:            req.WebhookHeaders,
		}
	}
	// Reject a bad proxy before the device exists.
	utils.PanicIfNeeded(validations.ValidateProxyURL(req.ProxyURL))

	device, err := handler.Service.AddDevice(c.Context(), req.DeviceID, webhook)
	utils.PanicIfNeeded(err)

	proxyURL := ""
	if req.ProxyURL != "" {
		settings, err := handler.Service.SetDeviceProxy(c.Context(), device.ID, req.ProxyURL)
		if err != nil {
			// Do not leave a device without the proxy it was created for; a retry
			// of the same request must not fail as a duplicate either.
			if removeErr := handler.Service.RemoveDevice(c.Context(), device.ID); removeErr != nil {
				logrus.Warnf("Could not remove device %s after its proxy failed to save: %v", device.ID, removeErr)
			}
			utils.PanicIfNeeded(err)
		}
		proxyURL = settings.ProxyURL
	}

	result := map[string]any{
		"id":           device.ID,
		"display_name": device.DisplayName,
		"jid":          device.JID,
		"state":        device.State,
		"created_at":   device.CreatedAt,
	}
	if webhook != nil {
		result["webhook_url"] = req.WebhookURL
		result["webhook_secret"] = req.WebhookSecret
		result["webhook_events"] = req.WebhookEvents
		result["webhook_insecure_skip_verify"] = req.WebhookInsecureSkipVerify
		result["webhook_headers"] = req.WebhookHeaders
	}
	if proxyURL != "" {
		result["proxy_url"] = proxyURL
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
	err := handler.Service.RemoveDevice(c.Context(), deviceID)
	utils.PanicIfNeeded(err)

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

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Login success",
		Results: map[string]any{
			"device_id":   deviceID,
			"qr_link":     fmt.Sprintf("%s://%s%s/%s", c.Scheme(), c.Host(), config.AppBasePath, response.ImagePath),
			"qr_duration": response.Duration,
		},
	})
}

func (handler *Device) LoginDeviceWithCode(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	code, err := handler.Service.LoginDeviceWithCode(c.Context(), deviceID, c.Query("phone"))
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
	deviceID := pathDeviceID(c)
	isConnected, isLoggedIn, err := handler.Service.GetStatus(c.Context(), deviceID)
	utils.PanicIfNeeded(err)
	jid := ""
	if device, err := handler.Service.GetDevice(c.Context(), deviceID); err == nil && device != nil {
		jid = device.JID
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Device status",
		Results: map[string]any{
			"device_id":    deviceID,
			"is_connected": isConnected,
			"is_logged_in": isLoggedIn,
			"jid":          jid,
		},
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
		return fiber.NewError(fiber.StatusBadRequest, "invalid WebAuthn assertion payload: "+err.Error())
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

// UpdateDeviceWebhook handles PATCH /devices/:device_id/webhook.
func (handler *Device) UpdateDeviceWebhook(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	var req struct {
		WebhookURL                *string           `json:"webhook_url"`
		WebhookSecret             string            `json:"webhook_secret"`
		WebhookEvents             string            `json:"webhook_events"`
		WebhookInsecureSkipVerify bool              `json:"webhook_insecure_skip_verify"`
		WebhookHeaders            map[string]string `json:"webhook_headers"`
	}

	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "Invalid request body",
			Results: nil,
		})
	}

	if req.WebhookURL == nil {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "webhook_url is required",
			Results: nil,
		})
	}

	config := &chatstorage.DeviceWebhookConfig{
		WebhookURL:                req.WebhookURL,
		WebhookSecret:             req.WebhookSecret,
		WebhookEvents:             req.WebhookEvents,
		WebhookInsecureSkipVerify: req.WebhookInsecureSkipVerify,
		WebhookHeaders:            req.WebhookHeaders,
	}

	err := handler.Service.SetDeviceWebhookConfig(c.Context(), deviceID, config)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Device webhook updated",
		Results: map[string]any{
			"device_id":                    deviceID,
			"webhook_url":                  *req.WebhookURL,
			"webhook_secret":               req.WebhookSecret,
			"webhook_events":               req.WebhookEvents,
			"webhook_insecure_skip_verify": req.WebhookInsecureSkipVerify,
			"webhook_headers":              req.WebhookHeaders,
		},
	})
}

// GetDeviceWebhook handles GET /devices/:device_id/webhook.
func (handler *Device) GetDeviceWebhook(c fiber.Ctx) error {
	deviceID := pathDeviceID(c)
	config, err := handler.Service.GetDeviceWebhookConfig(c.Context(), deviceID)
	utils.PanicIfNeeded(err)

	webhookURL := ""
	if config != nil && config.WebhookURL != nil {
		webhookURL = *config.WebhookURL
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Device webhook retrieved",
		Results: map[string]any{
			"device_id":   deviceID,
			"webhook_url": webhookURL,
			"webhook_secret": func() string {
				if config != nil {
					return config.WebhookSecret
				}
				return ""
			}(),
			"webhook_events": func() string {
				if config != nil {
					return config.WebhookEvents
				}
				return ""
			}(),
			"webhook_insecure_skip_verify": func() bool {
				if config != nil {
					return config.WebhookInsecureSkipVerify
				}
				return false
			}(),
			"webhook_headers": func() map[string]string {
				if config != nil {
					return config.WebhookHeaders
				}
				return nil
			}(),
		},
	})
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
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "proxy_url is required; send an empty string to use the global proxy",
		})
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
			return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Status: 400, Code: "BAD_REQUEST", Message: "Invalid request body"})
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
