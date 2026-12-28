package middleware

import (
	"io"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

func TestDeviceMiddlewareHeaderCompatibility(t *testing.T) {
	prev := config.AppBasePath
	config.AppBasePath = "/gowa"
	t.Cleanup(func() { config.AppBasePath = prev })
	manager := whatsapp.NewDeviceManager(nil, nil, nil)
	for _, id := range []string{"sales team", "sales+team", " sales team ", "only+plus", "only space"} {
		manager.AddDevice(whatsapp.NewDeviceInstance(id, nil, nil))
	}
	app := fiber.New()
	app.Use(DeviceMiddleware(manager))
	app.All("/*", func(c fiber.Ctx) error { return c.SendString(c.Locals("device_id").(string)) })
	for _, tc := range []struct{ path, header, want string }{
		{"/send/message", url.QueryEscape("sales team"), "sales team"},
		{"/send/schedules", "sales+team", "sales team"},
		{"/chats", "sales%2Bteam", "sales+team"},
		{"/chats", "%20sales%20team%20", " sales team "},
		{"/send/blasts", "sales+team", "sales+team"},
		{"/SEND/BLASTS/preview/", "sales+team", "sales+team"},
		{"/send/blasts/item/pause", "sales%20team", "sales team"},
		{"/send/blasts/item", "sales%2Bteam", "sales+team"},
		{"/send/blasts?device_id=sales+team", "", "sales team"},
		{"/send/blasts-other", "sales+team", "sales team"},
		// Missing aliases never fall back to a differently encoded sibling.
		{"/chats", "only+plus", ""},
		{"/send/blasts", "only+space", ""},
	} {
		req := httptest.NewRequest("GET", "/GoWa"+tc.path, nil)
		req.Header.Set(DeviceIDHeader, tc.header)
		resp, err := app.Test(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		if tc.want == "" {
			require.Equal(t, 404, resp.StatusCode, "%+v", tc)
		} else {
			require.Equal(t, tc.want, string(body), "%+v", tc)
		}
	}
}
