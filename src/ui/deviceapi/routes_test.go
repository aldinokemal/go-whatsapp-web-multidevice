package deviceapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeviceRouteScopes(t *testing.T) {
	for key, scopes := range routeScopes {
		if scopes != nil && len(scopes) == 0 {
			require.Contains(t, []string{"GET /mcp", "POST /mcp", "DELETE /mcp"}, key)
		}
		for _, scope := range scopes {
			require.Contains(t, oauth.SupportedScopes, scope, key)
		}
	}
	for _, tc := range []struct {
		route string
		scope string
		want  bool
	}{
		{"POST /send/message", oauth.ScopeSend, true},
		{"POST /send/message", oauth.ScopeRead, false},
		{"POST /message/:message_id/forward", oauth.ScopeSend, false},
		{"POST /message/:message_id/forward", oauth.ScopeRead + " " + oauth.ScopeSend, true},
		{"GET /group/invite-link", oauth.ScopeRead, false},
		{"POST /chat/:chat_jid/delete", oauth.ScopeDelete, false},
		{"POST /chat/:chat_jid/delete", oauth.ScopeDeleteChat, true},
		{"POST /user/my/privacy", oauth.ScopeManage, false},
		{"POST /user/block", oauth.ScopePrivacy, true},
		{"GET /devices/:device_id/passkey", oauth.ScopeRead, false},
		{"POST /devices/:device_id/logout", oauth.ScopeSession, true},
		{"GET /ws", oauth.ScopeRead, true},
		{"GET /call/audio", oauth.ScopeRead, false},
		{"GET /call/video", oauth.ScopeSend, false},
		{"GET /call/video", oauth.ScopeRead + " " + oauth.ScopeSend, true},
		{"POST /mcp", oauth.ScopePrivacy, true},
	} {
		method, path, _ := strings.Cut(tc.route, " ")
		got := allowsRoute(oauth.ParseScope(tc.scope), &fiber.Route{Method: method, Path: path}, "")
		assert.Equal(t, tc.want, got, "%s with %s", tc.route, tc.scope)
	}
}

func TestDeviceRouteMatchesFiberTemplate(t *testing.T) {
	base := config.AppBasePath
	t.Cleanup(func() { config.AppBasePath = base })
	config.AppBasePath = "Company/gowa/"
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		a := access{key: &chatstorage.DeviceAPIKey{}, grant: oauth.Grant{Scopes: oauth.SupportedScopes}}
		c.SetContext(context.WithValue(c.Context(), accessKey{}, a))
		return c.Next()
	})
	app.Use(AuthorizeRoute)
	group := app.Group(config.AppBasePath)
	for _, path := range []string{"/devices/:device_id/status", "/devices/:device_id/webhook", "/devices/:device_id/new"} {
		group.Get(path, func(c fiber.Ctx) error { return c.SendStatus(200) })
	}
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/company/GOWA/Devices/a%2Fb/STATUS///", 200},
		{"/company/GOWA/devices/name%2Btag/WEBHOOK/", 403},
		{"/Company/gowa/devices/test/new", 403},
		{"/Company/gowa/devices/test/%77ebhook", 403},
		{"/devices/test/status", 403},
	} {
		for _, method := range []string{"GET", "HEAD"} {
			res, err := app.Test(httptest.NewRequest(method, tc.path, nil))
			require.NoError(t, err)
			res.Body.Close()
			assert.Equal(t, tc.want, res.StatusCode, "%s %s", method, tc.path)
		}
	}
}
