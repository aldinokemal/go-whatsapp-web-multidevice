package cmd

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	uimcp "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// OAuth clients can only use the actions they were granted. Basic Auth keeps full access.
func TestMcpOAuthScopesLimitTools(t *testing.T) {
	oldMCP, oldOAuth, oldURI := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	oldIssuer, oldResource := config.McpOAuthIssuerURL, config.McpOAuthResourceURL
	t.Cleanup(func() {
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = oldMCP, oldOAuth, oldURI
		config.McpOAuthIssuerURL, config.McpOAuthResourceURL = oldIssuer, oldResource
	})
	config.McpEnabled, config.McpOAuthEnabled = true, true
	config.McpOAuthIssuerURL, config.McpOAuthResourceURL = "https://issuer.example", "https://issuer.example/mcp"
	config.McpOAuthDBURI = (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(t.TempDir(), "oauth.db"))}).String()

	app := fiber.New()
	srv, err := registerMcpOAuth(app, nil, uimcp.Deps{}, basicAuthAccounts{"user": "secret"}, nil)
	require.NoError(t, err)
	require.NotNil(t, srv)
	t.Cleanup(func() { require.NoError(t, srv.Close()) })
	token := grantAccessToken(t, app, url.Values{"grant_scope": {"whatsapp:read"}, "all_devices": {"1"}}, "whatsapp:read")

	call := func(authorize func(*http.Request), body string) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		authorize(req)
		resp, err := app.Test(req)
		require.NoError(t, err)
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		payload := string(raw)
		if i := strings.Index(payload, "data:"); i >= 0 {
			payload = strings.TrimSpace(strings.SplitN(payload[i+5:], "\n", 2)[0])
		}
		var decoded map[string]any
		require.NoError(t, json.Unmarshal([]byte(payload), &decoded), payload)
		return decoded
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	basic := func(r *http.Request) { r.SetBasicAuth("user", "secret") }
	toolNames := func(res map[string]any) []string {
		var names []string
		for _, tool := range res["result"].(map[string]any)["tools"].([]any) {
			names = append(names, tool.(map[string]any)["name"].(string))
		}
		return names
	}

	scoped := toolNames(call(bearer, toolsListRPC))
	assert.Contains(t, scoped, "whatsapp_chat")
	assert.NotContains(t, scoped, "whatsapp_send", "send has no read action")
	assert.Contains(t, toolNames(call(basic, toolsListRPC)), "whatsapp_send")

	revoke := call(bearer, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"whatsapp_message","arguments":{"action":"revoke","phone":"628","message_id":"X"}}}`)
	result := revoke["result"].(map[string]any)
	assert.Equal(t, true, result["isError"])
	assert.Contains(t, result["content"].([]any)[0].(map[string]any)["text"], "insufficient scope: whatsapp_message revoke requires whatsapp:delete")

	send := call(bearer, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"whatsapp_send","arguments":{"type":"text","phone":"628","message":"hi"}}}`)
	assert.NotNil(t, send["error"], "a filtered tool cannot be called: %v", send)

	status := call(bearer, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"whatsapp_app","arguments":{"action":"status"}}}`)
	text := status["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	assert.NotContains(t, text, "insufficient scope", "a read action passes the scope check")

	// Existing message deletion grants must never gain permission to erase a chat.
	token = grantAccessToken(t, app, url.Values{"grant_scope": {"whatsapp:read", "whatsapp:delete"}, "all_devices": {"1"}}, "whatsapp:read whatsapp:delete")
	const deleteChat = `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"whatsapp_chat","arguments":{"action":"delete","chat_jid":"123@g.us"}}}`
	result = call(bearer, deleteChat)["result"].(map[string]any)
	assert.Equal(t, true, result["isError"])
	assert.Contains(t, result["content"].([]any)[0].(map[string]any)["text"], "whatsapp_chat delete requires whatsapp:delete_chat")

	token = grantAccessToken(t, app, url.Values{"grant_scope": {"whatsapp:delete_chat"}, "all_devices": {"1"}}, "whatsapp:delete_chat")
	result = call(bearer, deleteChat)["result"].(map[string]any)
	assert.Contains(t, result["content"].([]any)[0].(map[string]any)["text"], "device identification required", "only the explicit grant reaches the chat handler")

	// A private group invite is a message, so a manage-only grant cannot send one.
	token = grantAccessToken(t, app, url.Values{"grant_scope": {"whatsapp:manage"}, "all_devices": {"1"}}, "whatsapp:manage")
	addCall := func(invite bool) string {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"whatsapp_group","arguments":{"action":"add_participants","group_id":"123@g.us","participants":["628"],"send_invite":%t}}}`, invite)
		return call(bearer, body)["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	assert.Contains(t, addCall(true), "insufficient scope: whatsapp_group add_participants requires whatsapp:send")
	assert.Contains(t, addCall(false), "device identification required", "a plain add needs only manage")
	token = grantAccessToken(t, app, url.Values{"grant_scope": {"whatsapp:manage", "whatsapp:send"}, "all_devices": {"1"}}, "whatsapp:send whatsapp:manage")
	assert.Contains(t, addCall(true), "device identification required", "both permissions allow the call")

	// Grants issued before whatsapp:privacy existed carry manage; they must not gain privacy changes.
	const setPrivacy = `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"whatsapp_user","arguments":{"action":"set_privacy","setting":"last_seen","value":"none"}}}`
	privacyText := func() string {
		return call(bearer, setPrivacy)["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	assert.Contains(t, privacyText(), "insufficient scope: whatsapp_user set_privacy requires whatsapp:privacy")
	token = grantAccessToken(t, app, url.Values{"grant_scope": {"whatsapp:privacy"}, "all_devices": {"1"}}, "whatsapp:privacy")
	assert.Contains(t, privacyText(), "device identification required", "only the explicit grant reaches the user handler")
}

// A token limited to one device cannot act on another, whether chosen by device_id or X-Device-Id.
func TestMcpOAuthDeviceRestriction(t *testing.T) {
	oldMCP, oldOAuth, oldURI := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	oldIssuer, oldResource := config.McpOAuthIssuerURL, config.McpOAuthResourceURL
	oldAuth, oldUI := config.AppBasicAuthCredential, config.AppUIEnabled
	t.Cleanup(func() {
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = oldMCP, oldOAuth, oldURI
		config.McpOAuthIssuerURL, config.McpOAuthResourceURL = oldIssuer, oldResource
		config.AppBasicAuthCredential, config.AppUIEnabled = oldAuth, oldUI
	})
	config.AppBasicAuthCredential, config.AppUIEnabled = []string{"user:secret"}, false
	config.McpEnabled, config.McpOAuthEnabled = true, true
	config.McpOAuthIssuerURL, config.McpOAuthResourceURL = "https://issuer.example", "https://issuer.example/mcp"
	config.McpOAuthDBURI = (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(t.TempDir(), "oauth.db"))}).String()
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	dm.AddDevice(whatsapp.NewDeviceInstance("dev-a", nil, nil))
	dm.AddDevice(whatsapp.NewDeviceInstance("dev-b", nil, nil))
	svc := services{dm: dm, Deps: uimcp.Deps{App: usecase.NewAppService(dm, nil)}}
	app, err := buildApp(t.Context(), svc)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	token := grantAccessToken(t, app, url.Values{"grant_scope": {"whatsapp:read"}, "grant_device": {"dev-a"}}, "whatsapp:read device:dev-a")

	status := func(header, argument string) string {
		t.Helper()
		args := `{"action":"status"}`
		if argument != "" {
			args = `{"action":"status","device_id":"` + argument + `"}`
		}
		req := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whatsapp_app","arguments":`+args+`}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Device-Id", header)
		resp, err := app.Test(req)
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(raw)
	}
	denied := "device dev-b is not allowed for this OAuth client"
	assert.Contains(t, status("", "dev-b"), denied)
	assert.Contains(t, status("dev-b", ""), denied)
	assert.Contains(t, status("dev-b", "dev-a"), "connected=false", "device_id overrides the header and dev-a is allowed")
	assert.Contains(t, status("dev-a", ""), "connected=false")
}

func grantAccessToken(t *testing.T, app *fiber.App, consent url.Values, wantScope string) string {
	t.Helper()
	postForm := func(path string, form url.Values) *http.Response {
		req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := app.Test(req)
		require.NoError(t, err)
		return resp
	}
	req := httptest.NewRequest("POST", "/oauth/register", strings.NewReader(
		`{"client_name":"Agent","redirect_uris":["https://agent.example/callback"],"application_type":"web","token_endpoint_auth_method":"none"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	var client struct {
		ClientID string `json:"client_id"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&client))

	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	form := url.Values{
		"response_type": {"code"}, "client_id": {client.ClientID}, "redirect_uri": {"https://agent.example/callback"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"resource": {"https://issuer.example/mcp"}, "username": {"user"}, "password": {"secret"},
	}
	resp = postForm("/oauth/authorize", form)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	page, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	ticket := regexp.MustCompile(`name="consent_token" value="([^"]+)"`).FindSubmatch(page)
	require.NotNil(t, ticket, "consent page: %s", page)
	form.Del("username")
	form.Del("password")
	form.Set("consent_token", string(ticket[1]))
	for key, values := range consent {
		form[key] = values
	}
	resp = postForm("/oauth/authorize", form)
	require.Equal(t, fiber.StatusFound, resp.StatusCode)
	callback, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)

	resp = postForm("/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "client_id": {client.ClientID}, "code": {callback.Query().Get("code")},
		"redirect_uri": {"https://agent.example/callback"}, "code_verifier": {verifier},
	})
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	var tokens struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&tokens))
	require.Equal(t, wantScope, tokens.Scope)
	return tokens.AccessToken
}
