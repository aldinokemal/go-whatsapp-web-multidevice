package cmd

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	uimcp "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	mcpoauth "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/spf13/viper"
)

func init() {
	rootCmd.PersistentFlags().BoolVar(
		&config.McpOAuthEnabled,
		"mcp-oauth-enabled",
		config.McpOAuthEnabled,
		"enable OAuth 2.1 for the MCP endpoint",
	)
	rootCmd.PersistentFlags().StringVar(
		&config.McpOAuthIssuerURL,
		"mcp-oauth-issuer-url",
		config.McpOAuthIssuerURL,
		"public HTTPS OAuth issuer URL, e.g. https://gowa.example.com",
	)
	rootCmd.PersistentFlags().StringVar(
		&config.McpOAuthResourceURL,
		"mcp-oauth-resource-url",
		config.McpOAuthResourceURL,
		"canonical public MCP resource URL; defaults to issuer origin + APP_BASE_PATH + /mcp",
	)
	rootCmd.PersistentFlags().StringVar(
		&config.McpOAuthDBURI,
		"mcp-oauth-db-uri",
		config.McpOAuthDBURI,
		"OAuth storage URI (keeps an existing storages/oauth.db, otherwise defaults to PostgreSQL DB_URI or file:storages/oauth.db)",
	)
}

// loadMcpOAuthEnvConfig runs from restServer after Cobra has parsed flags. It
// mirrors root.go's Viper binding while preserving the project's flag > env >
// .env priority for the OAuth settings added in this feature.
func loadMcpOAuthEnvConfig() {
	flags := rootCmd.PersistentFlags()
	if flag := flags.Lookup("mcp-oauth-enabled"); flag == nil || !flag.Changed {
		if viper.IsSet("mcp_oauth_enabled") {
			config.McpOAuthEnabled = viper.GetBool("mcp_oauth_enabled")
		}
	}
	if flag := flags.Lookup("mcp-oauth-issuer-url"); flag == nil || !flag.Changed {
		if value := strings.TrimSpace(viper.GetString("mcp_oauth_issuer_url")); value != "" {
			config.McpOAuthIssuerURL = value
		}
	}
	if flag := flags.Lookup("mcp-oauth-resource-url"); flag == nil || !flag.Changed {
		if value := strings.TrimSpace(viper.GetString("mcp_oauth_resource_url")); value != "" {
			config.McpOAuthResourceURL = value
		}
	}
	if flag := flags.Lookup("mcp-oauth-db-uri"); flag == nil || !flag.Changed {
		if value := strings.TrimSpace(viper.GetString("mcp_oauth_db_uri")); value != "" {
			config.McpOAuthDBURI = value
		}
	}
}

func mcpOAuthStorageOverride() string {
	return strings.TrimSpace(config.McpOAuthDBURI)
}

func mcpOAuthStorageURI() (string, error) {
	if uri := mcpOAuthStorageOverride(); uri != "" {
		return uri, nil
	}
	return defaultStoreURI(mcpoauth.DefaultStorageURI)
}

// registerMcpOAuth must run before the application's global Basic Auth
// middleware is installed so standards discovery, authorization, registration,
// and token endpoints remain reachable by OAuth clients.
func registerMcpOAuth(app *fiber.App, dm *whatsapp.DeviceManager, deps uimcp.Deps, accounts basicAuthAccounts, keys *deviceapi.Policy) (*mcpoauth.Server, error) {
	usernames := slices.Collect(maps.Keys(accounts))
	uri, err := mcpOAuthStorageURI()
	if err != nil {
		return nil, err
	}
	if !config.McpEnabled || !config.McpOAuthEnabled {
		return nil, mcpoauth.RevokeStoredGrants(uri, usernames)
	}
	if len(accounts) == 0 {
		return nil, errors.New("MCP OAuth requires APP_BASIC_AUTH credentials")
	}
	for username, password := range accounts {
		if username == "" || password == "" {
			return nil, errors.New("MCP OAuth requires a non-empty username and password")
		}
	}

	resourceURL := strings.TrimSpace(config.McpOAuthResourceURL)
	if resourceURL == "" {
		resourceURL, err = mcpoauth.DefaultResourceURL(config.McpOAuthIssuerURL, config.AppBasePath)
		if err != nil {
			return nil, err
		}
	}

	oauthServer, err := mcpoauth.New(mcpoauth.Config{
		IssuerURL:       config.McpOAuthIssuerURL,
		ResourceURL:     resourceURL,
		StorageURI:      uri,
		Usernames:       usernames,
		DeviceIDs:       deviceIDs(dm),
		DeviceProtected: keys.Protected,
	}, accounts.validate)
	if err != nil {
		return nil, err
	}

	oauthServer.RegisterPublic(app)

	var mcpRouter fiber.Router = app
	if config.AppBasePath != "" {
		mcpRouter = app.Group(config.AppBasePath)
	}
	useMcpOAuthMiddleware(mcpRouter, keys.Authenticate(oauthServer.MCPAuthMiddleware(accounts.validate)))
	uimcp.Register(mcpRouter, dm, deps)

	return oauthServer, nil
}

// useMcpOAuthMiddleware limits the OAuth-or-Basic challenge to the MCP
// transport. Mounting it on an empty-prefix group also intercepts unrelated
// REST/UI routes registered later and replaces their normal Basic challenge.
func useMcpOAuthMiddleware(router fiber.Router, auth fiber.Handler) {
	router.Use("/mcp", auth, deviceapi.AuthorizeRoute, middleware.BrowserOriginGuard(), middleware.IdempotencyKey())
}

// deviceIDs offers the registered device slots on the OAuth consent page.
func deviceIDs(dm *whatsapp.DeviceManager) func() []string {
	if dm == nil {
		return nil
	}
	return func() []string {
		devices := dm.ListDevices()
		ids := make([]string, 0, len(devices))
		for _, device := range devices {
			ids = append(ids, device.ID())
		}
		return ids
	}
}
