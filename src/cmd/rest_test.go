package cmd

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBasicAuthMiddleware(t *testing.T) {
	tests := []struct {
		name       string
		username   string
		password   string
		wantStatus int
	}{
		{
			name:       "accepts configured plaintext credential",
			username:   "user",
			password:   "secret",
			wantStatus: fiber.StatusOK,
		},
		{
			name:       "rejects wrong password",
			username:   "user",
			password:   "wrong",
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:       "rejects unknown user",
			username:   "unknown",
			password:   "secret",
			wantStatus: fiber.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Use(newBasicAuthMiddleware(map[string]string{"user": "secret"}))
			app.Get("/", func(c fiber.Ctx) error {
				return c.SendStatus(fiber.StatusOK)
			})

			req := httptest.NewRequest("GET", "/", nil)
			req.SetBasicAuth(tt.username, tt.password)

			resp, err := app.Test(req)
			require.NoError(t, err)
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}
}

func TestCORSPreflightAllowsUIHeaders(t *testing.T) {
	app := fiber.New()
	app.Use(newCORSMiddleware())
	app.Get("/app/info", func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})

	req := httptest.NewRequest("OPTIONS", "/app/info", nil)
	req.Header.Set("Origin", "https://ui.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	req.Header.Set("Access-Control-Request-Headers", "authorization,x-device-id,idempotency-key,mcp-session-id,mcp-protocol-version")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	assert.Equal(t, fiber.StatusNoContent, resp.StatusCode)
	assert.Equal(t, "*", resp.Header.Get("Access-Control-Allow-Origin"))
	allowedHeaders := strings.ToLower(resp.Header.Get("Access-Control-Allow-Headers"))
	assert.Contains(t, allowedHeaders, "authorization")
	assert.Contains(t, allowedHeaders, "x-device-id")
	assert.Contains(t, allowedHeaders, "idempotency-key")
	assert.Contains(t, allowedHeaders, "mcp-session-id")
	assert.Contains(t, allowedHeaders, "mcp-protocol-version")
}

func TestRestTrustedProxyClientIP(t *testing.T) {
	previous := config.AppTrustedProxies
	t.Cleanup(func() { config.AppTrustedProxies = previous })
	config.AppTrustedProxies = []string{"192.0.2.0/24"}
	app := fiber.New(restFiberConfig())
	app.Get("/", func(c fiber.Ctx) error {
		c.RequestCtx().SetRemoteAddr(&net.TCPAddr{IP: net.ParseIP(c.Query("peer"))})
		return c.SendString(c.IP())
	})
	for _, tt := range []struct{ peer, want string }{
		{"192.0.2.1", "203.0.113.5"},
		{"198.51.100.1", "198.51.100.1"},
	} {
		req := httptest.NewRequest("GET", "/?peer="+tt.peer, nil)
		req.Header.Set("X-Forwarded-Host", "dashboard.example.org")
		req.Header.Set("X-Forwarded-For", "198.51.100.2, 203.0.113.5, 192.0.2.2")
		resp, err := app.Test(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, tt.want, string(body))
	}
}

func TestCORSDoesNotApplyToOAuthAuthorizationEndpoint(t *testing.T) {
	previousEnabled := config.McpOAuthEnabled
	previousIssuer := config.McpOAuthIssuerURL
	config.McpOAuthEnabled = true
	config.McpOAuthIssuerURL = "https://gowa.example.com/gowa"
	t.Cleanup(func() {
		config.McpOAuthEnabled = previousEnabled
		config.McpOAuthIssuerURL = previousIssuer
	})

	app := fiber.New()
	app.Use(newCORSMiddleware())
	app.Get("/gowa/oauth/authorize", func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})

	req := httptest.NewRequest("GET", "/gowa/oauth/authorize", nil)
	req.Header.Set("Origin", "https://client.example.com")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))

	preflight := httptest.NewRequest("OPTIONS", "/gowa/oauth/authorize", nil)
	preflight.Header.Set("Origin", "https://client.example.com")
	preflight.Header.Set("Access-Control-Request-Method", "GET")
	preflightResp, err := app.Test(preflight)
	require.NoError(t, err)
	defer func() { require.NoError(t, preflightResp.Body.Close()) }()
	assert.Empty(t, preflightResp.Header.Get("Access-Control-Allow-Origin"))
}

func TestWebsocketQueryAuth(t *testing.T) {
	validQuery := base64.StdEncoding.EncodeToString([]byte("user:secret"))
	wrongQuery := base64.StdEncoding.EncodeToString([]byte("user:wrong"))

	newApp := func() *fiber.App {
		app := fiber.New()
		app.Use(middleware.WebsocketQueryAuth())
		app.Use(newBasicAuthMiddleware(map[string]string{"user": "secret"}))
		app.Get("/ws", func(c fiber.Ctx) error {
			return c.SendStatus(fiber.StatusOK)
		})
		return app
	}

	setUpgradeHeaders := func(req *http.Request) {
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
	}

	tests := []struct {
		name       string
		query      string
		upgrade    bool
		wantStatus int
	}{
		{
			name:       "upgrade with valid query credentials passes",
			query:      "?authorization=" + validQuery,
			upgrade:    true,
			wantStatus: fiber.StatusOK,
		},
		{
			name:       "upgrade with wrong query credentials is rejected",
			query:      "?authorization=" + wrongQuery,
			upgrade:    true,
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:       "upgrade without credentials is rejected",
			query:      "",
			upgrade:    true,
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:       "non-upgrade request ignores query credentials",
			query:      "?authorization=" + validQuery,
			upgrade:    false,
			wantStatus: fiber.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/ws"+tt.query, nil)
			if tt.upgrade {
				setUpgradeHeaders(req)
			}

			resp, err := newApp().Test(req)
			require.NoError(t, err)
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}

	t.Run("browser Basic header still wins over Basic query", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/ws?authorization="+wrongQuery, nil)
		setUpgradeHeaders(req)
		req.SetBasicAuth("user", "secret")
		resp, err := newApp().Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	})

	t.Run("plus signs decoded as spaces are restored", func(t *testing.T) {
		app := fiber.New()
		app.Use(middleware.WebsocketQueryAuth())
		app.Get("/ws", func(c fiber.Ctx) error {
			return c.SendString(string(c.Request().Header.Peek(fiber.HeaderAuthorization)))
		})

		req := httptest.NewRequest("GET", "/ws?authorization=AB+CD", nil)
		setUpgradeHeaders(req)

		resp, err := app.Test(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, "Basic AB+CD", string(body))
	})
}

func TestAppInfo(t *testing.T) {
	t.Run("returns server metadata", func(t *testing.T) {
		app := fiber.New()
		rest.InitRestAppInfo(app, nil, false)

		resp, err := app.Test(httptest.NewRequest("GET", "/app/info", nil))
		require.NoError(t, err)
		assert.Equal(t, fiber.StatusOK, resp.StatusCode)

		var payload struct {
			Code    string         `json:"code"`
			Results map[string]any `json:"results"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&payload))
		assert.Equal(t, "SUCCESS", payload.Code)
		assert.Equal(t, config.AppVersion, payload.Results["version"])
		assert.Equal(t, true, payload.Results["remove_avatar"])
		assert.Equal(t, true, payload.Results["chat_mute"])
		assert.Equal(t, true, payload.Results["newsletter_management"])
		assert.Equal(t, true, payload.Results["labels"])
		assert.Equal(t, true, payload.Results["privacy_update"])
		assert.Equal(t, true, payload.Results["video_note"])
		assert.Equal(t, true, payload.Results["group_status"])
		assert.Equal(t, true, payload.Results["ws_events"])
		assert.Equal(t, false, payload.Results["device_api_keys"])
		assert.EqualValues(t, config.WhatsappSettingMaxFileSize, payload.Results["max_file_size"])
		assert.EqualValues(t, config.WhatsappSettingMaxVideoSize, payload.Results["max_video_size"])
		assert.EqualValues(t, config.WhatsappSettingMaxImageSize, payload.Results["max_image_size"])
	})

	t.Run("reports device inbox auto-create only when the server can provision", func(t *testing.T) {
		enabled, webhook := config.ChatwootEnabled, config.ChatwootWebhookURL
		t.Cleanup(func() { config.ChatwootEnabled, config.ChatwootWebhookURL = enabled, webhook })

		cases := []struct {
			name    string
			enabled bool
			webhook string
			want    bool
		}{
			{"public webhook base", true, "https://gowa.example/chatwoot/webhook", true},
			{"no webhook base", true, "", false},
			{"webhook base without a host", true, "/chatwoot/webhook", false},
			{"chatwoot disabled", false, "https://gowa.example/chatwoot/webhook", false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				config.ChatwootEnabled, config.ChatwootWebhookURL = tc.enabled, tc.webhook
				app := fiber.New()
				rest.InitRestAppInfo(app, nil, false)

				resp, err := app.Test(httptest.NewRequest("GET", "/app/info", nil))
				require.NoError(t, err)
				var payload struct {
					Results map[string]any `json:"results"`
				}
				require.NoError(t, json.NewDecoder(resp.Body).Decode(&payload))
				assert.Equal(t, tc.want, payload.Results["chatwoot_device_auto_create"])
				assert.NotContains(t, payload.Results, "chatwoot_auto_create")
			})
		}
	})

	t.Run("requires credentials when basic auth is enabled", func(t *testing.T) {
		app := fiber.New()
		app.Use(newBasicAuthMiddleware(map[string]string{"user": "secret"}))
		rest.InitRestAppInfo(app, nil, false)

		resp, err := app.Test(httptest.NewRequest("GET", "/app/info", nil))
		require.NoError(t, err)
		assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)

		authed := httptest.NewRequest("GET", "/app/info", nil)
		authed.SetBasicAuth("user", "secret")
		resp, err = app.Test(authed)
		require.NoError(t, err)
		assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	})
}
