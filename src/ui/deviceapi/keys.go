package deviceapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/basicauth"
)

// AddScopes joins one page of the admin inventory to its active keys.
func (p *Policy) AddScopes(ctx context.Context, devices []device.Device) error {
	ids := make([]string, len(devices))
	for i := range devices {
		ids[i] = devices[i].ID
	}
	keys, err := p.repo.ListDeviceAPIKeyScopes(ctx, ids)
	if err != nil {
		return err
	}
	for i, slot := range devices {
		// A replacement can reuse the ID between listing and reading the keys.
		if key, ok := keys[slot.ID]; ok && key.CreatedAt.Equal(slot.CreatedAt) {
			devices[i].APIKeyScopes = strings.Fields(key.Scopes)
		}
	}
	return nil
}

// ChangeKey is available only to a verified global administrator. The slot
// creation time and prior hash are both part of the atomic update.
func (p *Policy) ChangeKey(c fiber.Ctx, id string, rotate bool) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	fail := func(status int, code, message string) error {
		return c.Status(status).JSON(utils.ResponseData{Status: status, Code: code, Message: message})
	}
	if p == nil || basicauth.UsernameFromContext(c) == "" {
		return Forbidden(c)
	}
	slot, ok := p.dm.GetDevice(id)
	if !ok {
		return fail(404, "DEVICE_NOT_FOUND", "Device not found")
	}
	ctx := c.Context()
	conflict := func() error {
		return fail(409, "DEVICE_API_KEY_CONFLICT", "The device or its key is not in the expected state")
	}
	old, err := p.repo.DeviceAPIKey(ctx, id)
	if err != nil {
		return Unavailable(c)
	}
	revoke := c.Method() == fiber.MethodDelete
	if (old != nil) != (revoke || rotate) {
		return conflict()
	}
	key := chatstorage.DeviceAPIKey{DeviceID: id, CreatedAt: slot.CreatedAt()}
	previous := ""
	if old != nil {
		previous = old.Hash
	}
	result := fiber.Map{"device_id": id}
	if !revoke {
		var body struct {
			Scopes []string `json:"scopes"`
		}
		if rotate && len(c.Body()) == 0 {
			body.Scopes = strings.Fields(old.Scopes)
		} else if json.Unmarshal(c.Body(), &body) != nil {
			return fail(400, "INVALID_DEVICE_API_SCOPES", "Provide a JSON object with a scopes array")
		}
		if !ValidateScopes(body.Scopes) {
			return fail(400, "INVALID_DEVICE_API_SCOPES", "Provide unique supported WhatsApp scopes")
		}
		var secret [32]byte
		rand.Read(secret[:])
		token := Prefix + base64.RawURLEncoding.EncodeToString(secret[:])
		key.Hash, key.Scopes = Hash(token), strings.Join(body.Scopes, " ")
		result["api_key"], result["scopes"] = token, body.Scopes
	}
	changed, err := p.repo.SetDeviceAPIKey(ctx, key, previous)
	// A failed acknowledgement may follow a successful commit. Make
	// existing sockets authenticate again in either case.
	if changed || err != nil {
		slot.InvalidateSockets()
	}
	if err != nil {
		return Unavailable(c)
	}
	if !changed {
		return conflict()
	}
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Device API key updated", Results: result})
}
