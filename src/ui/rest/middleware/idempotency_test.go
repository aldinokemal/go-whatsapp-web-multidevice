package middleware

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

func TestIdempotencyKeyMiddleware(t *testing.T) {
	prev := config.AppBasePath
	config.AppBasePath = "gowa/"
	t.Cleanup(func() { config.AppBasePath = prev })
	app := fiber.New()
	app.Use(IdempotencyKey())
	app.Post("/*", func(c fiber.Ctx) error {
		return c.SendString(whatsapp.IdempotencyKeyFromContext(c.Context()))
	})

	for _, tc := range []struct {
		path       string
		keys       []string
		wantStatus int
		wantBody   string
	}{
		{"/send/message", nil, 200, ""},
		{"/send/message", []string{"order-42"}, 200, "order-42"},
		{"/send/message", []string{strings.Repeat("a", 255)}, 200, strings.Repeat("a", 255)},
		{"/send/message", []string{""}, 200, ""},
		{"/send/message", []string{"   "}, 200, ""},
		{"/send/message", []string{"one", "two"}, 400, ""},
		{"/send/message", []string{"same", "same"}, 200, "same"},
		{"/send/message", []string{"same", "same", "other"}, 400, ""},
		{"/send/message", []string{"one", ""}, 400, ""},
		{"/send/message", []string{"", ""}, 400, ""},
		{"/send/message", []string{strings.Repeat("a", 256)}, 400, ""},
		{"/send/message", []string{"tab\there"}, 400, ""},
		{"/send/blasts", nil, 200, ""},
		{"/send/blasts", []string{"order-42"}, 200, "order-42"},
		{"/send/blasts", []string{""}, 400, ""},
		{"/SEND/BLASTS/", []string{"   "}, 400, ""},
		{"/send/blasts", []string{"one", "two"}, 400, ""},
		{"/send/blasts", []string{"same", "same"}, 400, ""},
		{"/send/blasts/preview", []string{"one", ""}, 400, ""},
		{"/SEND/BLASTS/id/resume", []string{"same", "same"}, 400, ""},
		{"/send/blasts-other", []string{""}, 200, ""},
	} {
		req := httptest.NewRequest("POST", "/Gowa"+tc.path, nil)
		for _, key := range tc.keys {
			req.Header.Add("Idempotency-Key", key)
		}
		resp, err := app.Test(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		require.Equal(t, tc.wantStatus, resp.StatusCode, "%s keys %q", tc.path, tc.keys)
		if tc.wantStatus == 200 {
			require.Equal(t, tc.wantBody, string(body))
		} else {
			require.Contains(t, string(body), "INVALID_IDEMPOTENCY_KEY")
		}
	}
}
