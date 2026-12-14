package middleware

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

func TestIdempotencyKeyMiddleware(t *testing.T) {
	app := fiber.New()
	app.Use(IdempotencyKey())
	app.Get("/", func(c fiber.Ctx) error {
		return c.SendString(whatsapp.IdempotencyKeyFromContext(c.Context()))
	})

	for _, tc := range []struct {
		keys       []string
		wantStatus int
		wantBody   string
	}{
		{nil, 200, ""},
		{[]string{"order-42"}, 200, "order-42"},
		{[]string{strings.Repeat("a", 255)}, 200, strings.Repeat("a", 255)},
		{[]string{""}, 400, ""},
		{[]string{"   "}, 400, ""},
		{[]string{"one", "two"}, 400, ""},
		{[]string{"same", "same"}, 400, ""},
		{[]string{"one", ""}, 400, ""},
		{[]string{strings.Repeat("a", 256)}, 400, ""},
		{[]string{"tab\there"}, 400, ""},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		for _, key := range tc.keys {
			req.Header.Add("Idempotency-Key", key)
		}
		resp, err := app.Test(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		require.Equal(t, tc.wantStatus, resp.StatusCode, "keys %q", tc.keys)
		if tc.wantStatus == 200 {
			require.Equal(t, tc.wantBody, string(body))
		} else {
			require.Contains(t, string(body), "INVALID_IDEMPOTENCY_KEY")
		}
	}
}
