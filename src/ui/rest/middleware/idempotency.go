package middleware

import (
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
)

// maxIdempotencyKeyLength bounds the Idempotency-Key header.
const maxIdempotencyKeyLength = 255

// IdempotencyKey passes an Idempotency-Key header to the send path. Repeating
// an immediate send with the same key on the same account returns the first
// result instead of sending again.
func IdempotencyKey() fiber.Handler {
	return func(c fiber.Ctx) error {
		keys := c.Request().Header.PeekAll("Idempotency-Key")
		if len(keys) == 0 {
			return c.Next()
		}
		if len(keys) != 1 || !validIdempotencyKey(keys[0]) {
			return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
				Status:  400,
				Code:    "INVALID_IDEMPOTENCY_KEY",
				Message: "Provide a single Idempotency-Key of 1-255 printable ASCII characters",
			})
		}
		// Fiber reuses header buffers after the request; keep an owned copy.
		c.SetContext(whatsapp.ContextWithIdempotencyKey(c.Context(), string(keys[0])))
		return c.Next()
	}
}

func validIdempotencyKey(key []byte) bool {
	if len(key) == 0 || len(key) > maxIdempotencyKeyLength {
		return false
	}
	for _, b := range key {
		if b < 0x20 || b > 0x7e {
			return false
		}
	}
	return true
}
