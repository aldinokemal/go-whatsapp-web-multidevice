package middleware

import (
	"strings"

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
		key := c.Get("Idempotency-Key")
		if key == "" {
			return c.Next()
		}
		if !validIdempotencyKey(key) {
			return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
				Status:  400,
				Code:    "INVALID_IDEMPOTENCY_KEY",
				Message: "Idempotency-Key must be 1-255 printable ASCII characters",
			})
		}
		// Fiber reuses header buffers after the request; keep an owned copy.
		c.SetContext(whatsapp.ContextWithIdempotencyKey(c.Context(), strings.Clone(key)))
		return c.Next()
	}
}

func validIdempotencyKey(key string) bool {
	if len(key) > maxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] > 0x7e {
			return false
		}
	}
	return true
}
