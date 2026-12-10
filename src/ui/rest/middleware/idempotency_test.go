package middleware

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/gofiber/fiber/v3"
)

func TestIdempotencyKeyMiddleware(t *testing.T) {
	app := fiber.New()
	app.Use(IdempotencyKey())
	app.Get("/", func(c fiber.Ctx) error {
		return c.SendString(whatsapp.IdempotencyKeyFromContext(c.Context()))
	})

	for _, tc := range []struct {
		key        string
		wantStatus int
		wantBody   string
	}{
		{"", 200, ""},
		{"order-42", 200, "order-42"},
		{strings.Repeat("a", 256), 400, ""},
		{"tab\there", 400, ""},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		if tc.key != "" {
			req.Header.Set("Idempotency-Key", tc.key)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body := make([]byte, 64)
		n, _ := resp.Body.Read(body)
		if resp.StatusCode != tc.wantStatus || (tc.wantStatus == 200 && string(body[:n]) != tc.wantBody) {
			t.Errorf("key %q: status %d body %q", tc.key, resp.StatusCode, body[:n])
		}
	}
}
