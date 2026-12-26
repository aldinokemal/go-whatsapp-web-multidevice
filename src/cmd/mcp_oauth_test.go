package cmd

import (
	"database/sql"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	uimcp "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	mcpoauth "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMcpOAuthStorageURI(t *testing.T) {
	configureStorage(t, "file:storages/whatsapp.db")
	oldOAuth := config.McpOAuthDBURI
	t.Cleanup(func() { config.McpOAuthDBURI = oldOAuth })
	check := func(want string) {
		t.Helper()
		got, err := mcpOAuthStorageURI()
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	config.McpOAuthDBURI = ""
	check(mcpoauth.DefaultStorageURI)
	config.DBURI = "postgresql://localhost/gowa"
	check(config.DBURI)
	// An existing chat database alone must not select SQLite for OAuth.
	require.NoError(t, os.Mkdir("storages", 0700))
	require.NoError(t, os.WriteFile("storages/chatstorage.db", nil, 0600))
	check(config.DBURI)
	require.NoError(t, os.WriteFile("storages/oauth.db", nil, 0600))
	check(mcpoauth.DefaultStorageURI)
	for _, override := range []string{"file:storages/oauth.db", "postgres://localhost/other"} {
		config.McpOAuthDBURI = override
		check(override)
	}
}

func TestMcpOAuthMiddlewareOnlyProtectsMcpRoute(t *testing.T) {
	tests := []struct {
		name     string
		basePath string
	}{
		{name: "root deployment"},
		{name: "base path deployment", basePath: "/gowa"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			var router fiber.Router = app
			if tt.basePath != "" {
				router = app.Group(tt.basePath)
			}

			useMcpOAuthMiddleware(router, func(c fiber.Ctx) error {
				c.Set(fiber.HeaderWWWAuthenticate, `Bearer resource_metadata="https://gowa.example.com/.well-known/oauth-protected-resource/mcp"`)
				return c.SendStatus(fiber.StatusUnauthorized)
			})
			router.Post("/mcp", func(c fiber.Ctx) error {
				return c.SendStatus(fiber.StatusNoContent)
			})

			app.Use(newBasicAuthMiddleware(map[string]string{"user": "secret"}))
			app.Get(tt.basePath+"/", func(c fiber.Ctx) error {
				return c.SendStatus(fiber.StatusOK)
			})
			app.Get("/favicon.ico", func(c fiber.Ctx) error {
				return c.SendStatus(fiber.StatusOK)
			})

			mcpResp, err := app.Test(httptest.NewRequest("POST", tt.basePath+"/mcp", nil))
			require.NoError(t, err)
			assert.Equal(t, fiber.StatusUnauthorized, mcpResp.StatusCode)
			assert.Contains(t, mcpResp.Header.Get(fiber.HeaderWWWAuthenticate), "Bearer")

			rootResp, err := app.Test(httptest.NewRequest("GET", tt.basePath+"/", nil))
			require.NoError(t, err)
			assert.Equal(t, fiber.StatusUnauthorized, rootResp.StatusCode)
			assert.Equal(t, `Basic realm="Restricted", charset="UTF-8"`, rootResp.Header.Get(fiber.HeaderWWWAuthenticate))

			faviconResp, err := app.Test(httptest.NewRequest("GET", "/favicon.ico", nil))
			require.NoError(t, err)
			assert.Equal(t, fiber.StatusUnauthorized, faviconResp.StatusCode)
			assert.Equal(t, `Basic realm="Restricted", charset="UTF-8"`, faviconResp.Header.Get(fiber.HeaderWWWAuthenticate))
		})
	}
}

func TestMcpOAuthStartupGrantLifecycle(t *testing.T) {
	oldMCP, oldOAuth, oldURI := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	oldIssuer, oldResource := config.McpOAuthIssuerURL, config.McpOAuthResourceURL
	t.Cleanup(func() {
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = oldMCP, oldOAuth, oldURI
		config.McpOAuthIssuerURL, config.McpOAuthResourceURL = oldIssuer, oldResource
	})
	config.McpOAuthIssuerURL = "https://issuer.example"
	config.McpOAuthResourceURL = "https://issuer.example/mcp"
	all := basicAuthAccounts{"former": "fixture-a", "current": "fixture-b"}
	remaining := basicAuthAccounts{"current": "fixture-b"}
	for _, tc := range []struct {
		name                          string
		mcp, oauth                    bool
		legacyDefault                 bool
		accounts                      basicAuthAccounts
		wantErr, failRevoke, readOnly bool
		former, current               int
	}{
		{name: "legacy PostgreSQL sessions and implicit SQLite OAuth", legacyDefault: true, mcp: true, oauth: true, accounts: remaining, current: 3},
		{name: "legacy PostgreSQL sessions and dormant SQLite OAuth", legacyDefault: true, accounts: remaining, current: 3},
		{name: "OAuth disabled", mcp: true, accounts: remaining, current: 3},
		{name: "MCP disabled", oauth: true, accounts: remaining, current: 3},
		{name: "inactive with no accounts"},
		{name: "inactive read-only store without removals", readOnly: true, accounts: all, former: 3, current: 3},
		{name: "inactive read-only store requiring revocation", readOnly: true, accounts: remaining, wantErr: true, former: 3, current: 3},
		{name: "active storage error", mcp: true, oauth: true, accounts: remaining, failRevoke: true, wantErr: true, former: 3, current: 3},
		{name: "inactive storage error", mcp: true, accounts: remaining, failRevoke: true, wantErr: true, former: 3, current: 3},
		{name: "active with no accounts", mcp: true, oauth: true, wantErr: true, former: 3, current: 3},
		{name: "active with an empty username", mcp: true, oauth: true, accounts: basicAuthAccounts{"": "fixture"}, wantErr: true, former: 3, current: 3},
		{name: "active with an empty password", mcp: true, oauth: true, accounts: basicAuthAccounts{"current": ""}, wantErr: true, former: 3, current: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.legacyDefault {
				configureStorage(t, "postgresql://localhost/legacy")
				// Before v10.3 the default was this same file even with PostgreSQL sessions.
				config.McpOAuthDBURI = "file:storages/oauth.db"
			} else {
				config.McpOAuthDBURI = (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(t.TempDir(), "oauth.db"))}).String()
			}
			startActive := func() {
				t.Helper()
				config.McpEnabled, config.McpOAuthEnabled = true, true
				srv, err := registerMcpOAuth(fiber.New(), nil, uimcp.Deps{}, all, nil)
				require.NoError(t, err)
				require.NotNil(t, srv)
				require.NoError(t, srv.Close())
			}
			startActive()
			db, err := sql.Open(sqlite.DriverName, config.McpOAuthDBURI)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			_, err = db.Exec(`INSERT INTO oauth_clients
				(client_id, client_name, redirect_uris_json, application_type, token_endpoint_auth_method, created_at)
				VALUES ('shared', 'fixture', '[]', 'web', 'none', 0)`)
			require.NoError(t, err)
			for subject := range all {
				_, err = db.Exec(`INSERT INTO oauth_authorization_codes
					(code_hash, client_id, subject, redirect_uri, code_challenge, resource, scope, expires_at, created_at)
					VALUES (?, 'shared', ?, '', '', '', 'whatsapp:read', 4102444800, 0)`, subject, subject)
				require.NoError(t, err)
				for _, kind := range []string{"access", "refresh"} {
					_, err = db.Exec(`INSERT INTO oauth_tokens
						(token_hash, token_type, family_id, client_id, subject, resource, scope, expires_at, created_at)
						VALUES (?1 || ?2, ?2, ?1, 'shared', ?1, '', 'whatsapp:read', 4102444800, 0)`, subject, kind)
					require.NoError(t, err)
				}
			}

			if tc.failRevoke {
				_, err = db.Exec(`CREATE TRIGGER fail_revoke BEFORE DELETE ON oauth_tokens
					BEGIN SELECT RAISE(ABORT, 'fixture revoke failure'); END`)
				require.NoError(t, err)
			}
			storeURI := config.McpOAuthDBURI
			if tc.legacyDefault {
				config.McpOAuthDBURI = ""
				uri, err := mcpOAuthStorageURI()
				require.NoError(t, err)
				require.Equal(t, storeURI, uri)
			}
			if tc.readOnly {
				config.McpOAuthDBURI += "?mode=ro"
			}
			config.McpEnabled, config.McpOAuthEnabled = tc.mcp, tc.oauth
			app := fiber.New()
			srv, err := registerMcpOAuth(app, nil, uimcp.Deps{}, tc.accounts, nil)
			if tc.failRevoke {
				require.ErrorContains(t, err, "fixture revoke failure")
			}
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if tc.mcp && tc.oauth && !tc.wantErr {
				require.NotNil(t, srv)
				require.NoError(t, srv.Close())
			} else {
				require.Empty(t, app.GetRoutes())
				require.Nil(t, srv)
			}

			// Restore both names before checking, without using any pending grant.
			config.McpOAuthDBURI = storeURI
			startActive()
			for subject, want := range map[string]int{"former": tc.former, "current": tc.current} {
				var grants int
				require.NoError(t, db.QueryRow(`SELECT
					(SELECT count(*) FROM oauth_authorization_codes WHERE subject = ?) +
					(SELECT count(*) FROM oauth_tokens WHERE subject = ?)`, subject, subject).Scan(&grants))
				require.Equal(t, want, grants, subject)
			}
		})
	}

	t.Run("inactive leaves unrelated SQLite schema intact", func(t *testing.T) {
		config.McpEnabled, config.McpOAuthEnabled = true, false
		config.McpOAuthDBURI = (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(t.TempDir(), "unrelated.db"))}).String()
		db, err := sql.Open(sqlite.DriverName, config.McpOAuthDBURI)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		_, err = db.Exec(`CREATE TABLE unrelated (id INTEGER)`)
		require.NoError(t, err)

		app := fiber.New()
		_, err = registerMcpOAuth(app, nil, uimcp.Deps{}, remaining, nil)
		require.NoError(t, err)
		require.Empty(t, app.GetRoutes())
		var objects string
		require.NoError(t, db.QueryRow(`SELECT group_concat(name) FROM sqlite_schema`).Scan(&objects))
		require.Equal(t, "unrelated", objects)
	})

	t.Run("inactive without previous OAuth storage", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "storages")
		config.McpOAuthDBURI = "file:" + filepath.ToSlash(filepath.Join(dir, "oauth.db"))
		config.McpEnabled, config.McpOAuthEnabled = true, false
		srv, err := registerMcpOAuth(fiber.New(), nil, uimcp.Deps{}, nil, nil)
		require.NoError(t, err)
		require.Nil(t, srv)
		_, err = os.Stat(dir)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}
