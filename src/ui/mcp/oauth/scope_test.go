package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScopeStringRoundTrip(t *testing.T) {
	grant := Grant{Scopes: []string{ScopeSend, ScopeRead}, Devices: []string{"dev b", "a:1"}}
	raw := grant.String()
	assert.Equal(t, "whatsapp:read whatsapp:send device:dev%20b device:a:1", raw)
	assert.Equal(t, Grant{Scopes: []string{ScopeRead, ScopeSend}, Devices: []string{"dev b", "a:1"}}, ParseScope(raw))

	all := ParseScope("whatsapp:manage mcp unknown")
	assert.Equal(t, []string{ScopeManage}, all.Scopes)
	assert.True(t, all.AllowsDevice("anything"), "no device tokens means every device")
	assert.False(t, all.Allows(ScopeRead))
}

func TestConsentGrantsTickedScopesAndDevices(t *testing.T) {
	srv, app := newOAuthTestServer(t, testIssuer, testResource)
	srv.deviceIDs = func() []string { return []string{"dev b", "dev-a"} }
	clientID := registerTestClient(t, app)
	verifier := strings.Repeat("d", 43)
	sum := sha256.Sum256([]byte(verifier))
	request := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {testRedirect},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"resource":              {testResource},
		"scope":                 {"mcp"},
	}
	readPage := func(resp *http.Response) string {
		t.Helper()
		page, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(page)
	}
	countCodes := func() (n int) {
		require.NoError(t, srv.store.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM oauth_authorization_codes`).Scan(&n))
		return n
	}

	// Before sign-in the page asks only for credentials and names no device.
	resp, err := app.Test(httptest.NewRequest("GET", "/oauth/authorize?"+request.Encode(), nil))
	require.NoError(t, err)
	login := readPage(resp)
	assert.NotContains(t, login, "dev b")
	assert.NotContains(t, login, "grant_scope")
	signedIn := func(password string) url.Values {
		form := url.Values{}
		for key, values := range request {
			form[key] = values
		}
		form.Set("username", "user")
		form.Set("password", password)
		return form
	}
	resp = postForm(t, app, "/oauth/authorize", signedIn("wrong"))
	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
	assert.NotContains(t, readPage(resp), "dev b", "a failed sign-in shows no device")

	// After sign-in the consent page lists every permission (read, send and
	// manage pre-ticked for an unknown request; delete and session never) and
	// every device, with "All devices" unticked.
	resp = postForm(t, app, "/oauth/authorize", signedIn("secret"))
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	page := readPage(resp)
	for _, scope := range []string{ScopeRead, ScopeSend, ScopeManage} {
		assert.Contains(t, page, `value="`+scope+`" checked`)
	}
	for _, scope := range []string{ScopePrivacy, ScopeDelete, ScopeDeleteChat, ScopeSession} {
		assert.Contains(t, page, `value="`+scope+`">`, "privacy and destructive permissions are opt-in")
	}
	assert.Contains(t, page, `name="grant_device" value="dev b">`)
	assert.Contains(t, page, `name="grant_device" value="dev-a">`)
	assert.Contains(t, page, `name="all_devices" value="1">`, "all devices is opt-in")
	assert.NotContains(t, page, `name="password"`, "the consent step does not carry the password")
	token := consentTokenPattern.FindStringSubmatch(page)[1]

	consent := func(change func(url.Values)) *http.Response {
		form := url.Values{"consent_token": {token}}
		for key, values := range request {
			form[key] = values
		}
		change(form)
		return postForm(t, app, "/oauth/authorize", form)
	}
	resp = consent(func(f url.Values) { f.Set("grant_device", "dev-a") })
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode, "no permission ticked")
	retry := readPage(resp)
	assert.Contains(t, retry, `name="consent_token"`, "an invalid choice keeps the consent step")
	assert.Contains(t, retry, `role="alert"`)
	assert.Contains(t, retry, `name="grant_device" value="dev-a" checked`)
	assert.NotContains(t, retry, `value="`+ScopeRead+`" checked`, "a retry must not restore defaults")
	resp = consent(func(f url.Values) { f.Set("grant_scope", ScopeRead) })
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode, "all devices unticked and no device picked")
	retry = readPage(resp)
	assert.Contains(t, retry, `value="`+ScopeRead+`" checked`)
	assert.NotContains(t, retry, `value="`+ScopeSend+`" checked`, "a missing device must not expand the user's permissions")
	resp = consent(func(f url.Values) { f.Set("grant_scope", ScopeRead); f.Set("grant_device", "dev-z") })
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode, "unknown device")
	assert.NotContains(t, readPage(resp), "dev-z")
	resp = consent(func(f url.Values) {
		f.Set("grant_scope", ScopeRead)
		f.Set("all_devices", "1")
		f.Set("client_id", "other")
	})
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode, "the ticket is bound to the original request")
	resp = consent(func(f url.Values) {
		f.Set("grant_scope", ScopeRead)
		f.Set("all_devices", "1")
		f.Set("code_challenge", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	})
	assert.Contains(t, readPage(resp), "expired", "a changed PKCE challenge does not match the ticket")
	require.Zero(t, countCodes())

	resp = consent(func(f url.Values) { f.Set("grant_scope", ScopeRead); f["grant_device"] = []string{"dev b", "dev b"} })
	require.Equal(t, fiber.StatusFound, resp.StatusCode)
	callback, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	tokens := exchangeTestCode(t, app, clientID, callback.Query().Get("code"), verifier, testResource)
	assert.Equal(t, "whatsapp:read device:dev%20b", tokens.Scope)

	resp = consent(func(f url.Values) { f.Set("grant_scope", ScopeRead); f.Set("all_devices", "1") })
	assert.Contains(t, readPage(resp), "expired", "a ticket is single-use")
	assert.Equal(t, 1, countCodes())
}

func TestConsentTicketExpires(t *testing.T) {
	srv, app := newOAuthTestServer(t, testIssuer, testResource)
	clientID := registerTestClient(t, app)
	sum := sha256.Sum256([]byte(strings.Repeat("x", 43)))
	form := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {testRedirect},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"resource": {testResource}, "username": {"user"}, "password": {"secret"},
	}
	token := signIn(t, app, form)
	start := srv.now()
	srv.now = func() time.Time { return start.Add(consentTTL) }
	form.Del("username")
	form.Del("password")
	form.Set("consent_token", token)
	form.Set("grant_scope", ScopeRead)
	form.Set("all_devices", "1")
	resp := postForm(t, app, "/oauth/authorize", form)
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	page, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(page), "expired")
	assert.Contains(t, string(page), `name="password"`, "an expired ticket returns to sign-in")
}

func TestConsentExcludesDeviceAPIKeys(t *testing.T) {
	srv, app := newOAuthTestServer(t, testIssuer, testResource)
	srv.deviceIDs = func() []string { return []string{"private", "changing", "shared"} }
	protected := map[string]bool{"private": true}
	var lookupErr error
	srv.deviceProtected = func(_ context.Context, id string) (bool, error) {
		return protected[id], lookupErr
	}
	verifier := strings.Repeat("a", 43)
	sum := sha256.Sum256([]byte(verifier))
	form := url.Values{
		"response_type": {"code"}, "client_id": {registerTestClient(t, app)}, "redirect_uri": {testRedirect},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"resource": {testResource}, "username": {"user"}, "password": {"secret"},
	}
	page := func(status int) string {
		t.Helper()
		resp := postForm(t, app, "/oauth/authorize", form)
		defer resp.Body.Close()
		require.Equal(t, status, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.NotContains(t, string(body), `name="grant_device" value="private"`)
		assert.NotContains(t, string(body), `name="all_devices"`)
		return string(body)
	}
	login := page(fiber.StatusOK)
	require.Contains(t, login, `name="grant_device" value="changing"`)
	form.Del("username")
	form.Del("password")
	form.Set("consent_token", consentTokenPattern.FindStringSubmatch(login)[1])
	form.Set("grant_scope", ScopeRead)

	protected["changing"] = true
	form.Set("grant_device", "changing")
	assert.NotContains(t, page(fiber.StatusBadRequest), `name="grant_device" value="changing"`)
	form["grant_device"] = []string{"shared", "private"}
	assert.Contains(t, page(fiber.StatusBadRequest), `name="grant_device" value="shared" checked`)
	form.Set("all_devices", "1")
	page(fiber.StatusBadRequest)
	form.Del("all_devices")
	form.Set("grant_device", "shared")
	lookupErr = context.DeadlineExceeded
	page(fiber.StatusServiceUnavailable)
	lookupErr = nil
	protected["shared"] = true
	assert.NotContains(t, page(fiber.StatusBadRequest), `name="grant_device"`)
	delete(protected, "shared")
	resp := postForm(t, app, "/oauth/authorize", form)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusFound, resp.StatusCode)
	callback, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	tokens := exchangeTestCode(t, app, form.Get("client_id"), callback.Query().Get("code"), verifier, testResource)
	assert.Equal(t, "whatsapp:read device:shared", tokens.Scope)
}

func TestScopeMetadataAndChallenge(t *testing.T) {
	srv, app := newOAuthTestServer(t, testIssuer, testResource)
	resp, err := app.Test(httptest.NewRequest("GET", "/.well-known/oauth-protected-resource/mcp", nil))
	require.NoError(t, err)
	var metadata struct {
		ScopesSupported []string `json:"scopes_supported"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&metadata))
	assert.Equal(t, SupportedScopes, metadata.ScopesSupported)

	app.Post("/mcp", srv.MCPAuthMiddleware(nil))
	resp, err = app.Test(httptest.NewRequest("POST", "/mcp", nil))
	require.NoError(t, err)
	assert.Contains(t, resp.Header.Get("WWW-Authenticate"), `scope="whatsapp:read whatsapp:send whatsapp:manage whatsapp:privacy whatsapp:delete whatsapp:delete_chat whatsapp:session"`)
}

func TestReopenRevokesLegacyAllAccessGrants(t *testing.T) {
	cfg := Config{IssuerURL: testIssuer, ResourceURL: testResource, StorageURI: filepath.Join(t.TempDir(), "oauth.db")}
	validate := func(string, string) bool { return true }
	srv, err := New(cfg, validate)
	require.NoError(t, err)
	now := srv.now()
	client := Client{ID: "legacy", RedirectURIs: []string{testRedirect}, CreatedAt: now}
	require.NoError(t, srv.store.createClient(t.Context(), client))
	verifier := strings.Repeat("l", 43)
	sum := sha256.Sum256([]byte(verifier))
	issue := func(scope string) TokenPair {
		code, err := srv.store.issueAuthorizationCode(t.Context(), AuthorizationGrant{
			ClientID: client.ID, Subject: "user", RedirectURI: testRedirect, Resource: testResource,
			CodeChallenge: base64.RawURLEncoding.EncodeToString(sum[:]), Scope: scope,
		}, now, codeTTL)
		require.NoError(t, err)
		pair, err := srv.store.exchangeAuthorizationCode(t.Context(), CodeExchange{
			ClientID: client.ID, Code: code, RedirectURI: testRedirect, CodeVerifier: verifier,
		}, now, accessTokenTTL, refreshTokenTTL)
		require.NoError(t, err)
		return pair
	}
	legacy, scoped := issue(legacyScope), issue(ScopeRead)
	require.NoError(t, srv.Close())

	reopened, err := New(cfg, validate)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	_, err = reopened.store.validateAccessToken(t.Context(), legacy.AccessToken, testResource, now)
	require.ErrorIs(t, err, ErrInvalidToken)
	principal, err := reopened.store.validateAccessToken(t.Context(), scoped.AccessToken, testResource, now)
	require.NoError(t, err)
	assert.Equal(t, ScopeRead, principal.Scope)
}

func TestScopeOptionsNeverPreselectDestructiveScopes(t *testing.T) {
	for _, requested := range []string{"", "mcp", strings.Join(SupportedScopes, " ")} {
		for _, option := range scopeOptions(requested) {
			risky := option.Value == ScopePrivacy || option.Value == ScopeDelete || option.Value == ScopeDeleteChat || option.Value == ScopeSession
			assert.Equal(t, !risky, option.Checked, "request %q, scope %s", requested, option.Value)
		}
	}
	options := scopeOptions(ScopeRead)
	assert.True(t, options[0].Checked)
	assert.False(t, options[1].Checked, "unrequested send stays unticked")
}
