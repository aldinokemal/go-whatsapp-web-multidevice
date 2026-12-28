package cmd

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/stretchr/testify/require"
)

// Exercise both MCP mounts and all optional endpoints. The exact comparison
// catches stale policies as well as newly registered routes without a policy.
func TestEveryRouteHasADeviceAPIPolicy(t *testing.T) {
	auth, ui, base := config.AppBasicAuthCredential, config.AppUIEnabled, config.AppBasePath
	chatwoot, voice := config.ChatwootEnabled, config.WhatsappVoIPEnabled
	mcp, oauth, uri := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	issuer, resource := config.McpOAuthIssuerURL, config.McpOAuthResourceURL
	t.Cleanup(func() {
		config.AppBasicAuthCredential, config.AppUIEnabled, config.AppBasePath = auth, ui, base
		config.ChatwootEnabled, config.WhatsappVoIPEnabled = chatwoot, voice
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = mcp, oauth, uri
		config.McpOAuthIssuerURL, config.McpOAuthResourceURL = issuer, resource
	})
	config.AppBasicAuthCredential, config.AppUIEnabled = []string{"admin:fixture"}, false
	config.ChatwootEnabled, config.WhatsappVoIPEnabled, config.McpEnabled = true, true, true
	for _, prefix := range []string{"", "/Company/gowa"} {
		config.AppBasePath, config.McpOAuthEnabled = prefix, prefix != ""
		config.McpOAuthIssuerURL, config.McpOAuthResourceURL = "https://issuer.example"+prefix, ""
		config.McpOAuthDBURI = "file:" + filepath.Join(t.TempDir(), "oauth.db")
		app, err := buildApp(t.Context(), services{dm: whatsapp.NewDeviceManager(nil, nil, nil), Call: usecase.NewCallService(nil)})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
		app.Handler() // include Fiber's automatic HEAD routes without starting a listener

		// These endpoints are registered before application authentication.
		want := []string{"GET /health", "POST " + prefix + "/chatwoot/webhook", "POST " + prefix + "/chatwoot/webhook/:device_id"}
		if config.McpOAuthEnabled {
			want = append(want,
				"GET /.well-known/oauth-authorization-server"+prefix,
				"GET /.well-known/oauth-protected-resource"+prefix+"/mcp",
				"POST "+prefix+"/oauth/register", "GET "+prefix+"/oauth/authorize",
				"POST "+prefix+"/oauth/authorize", "POST "+prefix+"/oauth/token",
				"POST "+prefix+"/oauth/revoke",
			)
		}
		for _, key := range deviceapi.ClassifiedRoutes() {
			method, path, _ := strings.Cut(key, " ")
			want = append(want, method+" "+prefix+path)
		}
		for _, key := range want {
			if path, ok := strings.CutPrefix(key, "GET "); ok {
				want = append(want, "HEAD "+path)
			}
		}
		var got []string
		for _, route := range app.GetRoutes(true) {
			got = append(got, route.Method+" "+route.Path)
		}
		require.ElementsMatch(t, want, got, "base path %q", prefix)

		// Fiber omits Use routes above. A new middleware prefix might serve
		// content directly, as /statics does, so review it explicitly too.
		middleware := []string{"/", prefix, prefix + "/", prefix + "/statics",
			prefix + "/chatwoot/webhook", prefix + "/ws", prefix + "/mcp"}
		for _, route := range app.GetRoutes() {
			if !slices.Contains(got, route.Method+" "+route.Path) {
				require.Contains(t, middleware, route.Path, "unclassified middleware")
			}
		}
	}
}
