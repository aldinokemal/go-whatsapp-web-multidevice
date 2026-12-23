package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testIssuer   = "https://gowa.example.com"
	testResource = "https://gowa.example.com/mcp"
	testRedirect = "https://claude.ai/api/mcp/auth_callback"
)

func newOAuthTestServer(t *testing.T, issuer, resource string) (*Server, *fiber.App) {
	t.Helper()

	dbPath := filepath.Join(t.TempDir(), "oauth.db")
	srv, err := New(Config{
		IssuerURL:   issuer,
		ResourceURL: resource,
		StorageURI:  dbPath,
	}, func(username, password string) bool {
		return username == "user" && password == "secret"
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, srv.Close()) })

	app := fiber.New()
	srv.RegisterPublic(app)
	return srv, app
}

func TestNewWithCustomValidatorPreservesExistingGrant(t *testing.T) {
	ctx := t.Context()
	cfg := Config{IssuerURL: testIssuer, ResourceURL: testResource,
		StorageURI: filepath.Join(t.TempDir(), "oauth.db")}
	validate := func(username, password string) bool { return username == "fixture-a" && password == "fixture" }

	srv, err := New(cfg, validate)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, srv.Close()) })
	now := srv.now()
	client := Client{ID: "fixture-client", RedirectURIs: []string{testRedirect}, CreatedAt: now}
	require.NoError(t, srv.store.createClient(ctx, client))
	verifier := strings.Repeat("s", 43)
	sum := sha256.Sum256([]byte(verifier))
	code, err := srv.store.issueAuthorizationCode(ctx, AuthorizationGrant{
		ClientID: client.ID, Subject: "fixture-a", RedirectURI: testRedirect, Resource: testResource,
		CodeChallenge: base64.RawURLEncoding.EncodeToString(sum[:]), Scope: ScopeRead,
	}, now, codeTTL)
	require.NoError(t, err)
	require.NoError(t, srv.Close())

	reopened, err := New(cfg, validate)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	pair, err := reopened.store.exchangeAuthorizationCode(ctx, CodeExchange{
		ClientID: client.ID, Code: code, RedirectURI: testRedirect, CodeVerifier: verifier,
	}, now, accessTokenTTL, refreshTokenTTL)
	require.NoError(t, err)
	principal, err := reopened.store.validateAccessToken(ctx, pair.AccessToken, testResource, now)
	require.NoError(t, err)
	require.Equal(t, "fixture-a", principal.Subject)
}

func TestRestartRevokesRemovedAccountGrants(t *testing.T) {
	checkRestartRevokesRemovedAccountGrants(t, "file:"+filepath.ToSlash(filepath.Join(t.TempDir(), "oauth.db")))
}

func checkRestartRevokesRemovedAccountGrants(t *testing.T, uri string) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{IssuerURL: testIssuer, ResourceURL: testResource, StorageURI: uri}
	open := func(usernames ...string) *Server {
		t.Helper()
		cfg.Usernames = usernames
		srv, err := New(cfg, func(username, password string) bool {
			return slices.Contains(usernames, username) && password == "fixture"
		})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, srv.Close()) })
		return srv
	}

	const removed, retained = "fixture-a", "fixture-b"
	srv := open(removed, retained)
	now := srv.now()
	client := Client{ID: "fixture-client", RedirectURIs: []string{testRedirect}, CreatedAt: now}
	require.NoError(t, srv.store.createClient(ctx, client))
	verifier := strings.Repeat("b", 43)
	sum := sha256.Sum256([]byte(verifier))
	issueCode := func(subject string) CodeExchange {
		t.Helper()
		code, err := srv.store.issueAuthorizationCode(ctx, AuthorizationGrant{
			ClientID: client.ID, Subject: subject, RedirectURI: testRedirect,
			CodeChallenge: base64.RawURLEncoding.EncodeToString(sum[:]), Resource: testResource, Scope: ScopeRead,
		}, now, codeTTL)
		require.NoError(t, err)
		return CodeExchange{ClientID: client.ID, Code: code, RedirectURI: testRedirect, CodeVerifier: verifier}
	}
	issuePair := func(subject string) TokenPair {
		t.Helper()
		pair, err := srv.store.exchangeAuthorizationCode(ctx, issueCode(subject), now, accessTokenTTL, refreshTokenTTL)
		require.NoError(t, err)
		return pair
	}
	former := issuePair(removed)
	unused := issuePair(removed)
	current := issuePair(retained)
	pending := issueCode(removed)
	require.NoError(t, srv.Close())

	checkRevoked := func(srv *Server, pair TokenPair) {
		t.Helper()
		_, err := srv.store.validateAccessToken(ctx, pair.AccessToken, testResource, now)
		require.ErrorIs(t, err, ErrInvalidToken)
		_, err = srv.store.rotateRefreshToken(ctx, RefreshExchange{ClientID: client.ID, RefreshToken: pair.RefreshToken}, now, accessTokenTTL, refreshTokenTTL)
		require.ErrorIs(t, err, ErrInvalidGrant)
	}
	srv = open(retained)
	require.False(t, srv.store.allowsSubject(removed))
	require.True(t, srv.store.allowsSubject(retained))
	checkRevoked(srv, former)
	principal, err := srv.store.validateAccessToken(ctx, current.AccessToken, testResource, now)
	require.NoError(t, err)
	require.Equal(t, retained, principal.Subject)
	rotated, err := srv.store.rotateRefreshToken(ctx, RefreshExchange{ClientID: client.ID, RefreshToken: current.RefreshToken}, now, accessTokenTTL, refreshTokenTTL)
	require.NoError(t, err)
	require.NoError(t, srv.Close())

	srv = open(removed, retained)
	// This family was never presented while the account was absent.
	checkRevoked(srv, unused)
	_, err = srv.store.exchangeAuthorizationCode(ctx, pending, now, accessTokenTTL, refreshTokenTTL)
	require.ErrorIs(t, err, ErrInvalidGrant)
	principal, err = srv.store.validateAccessToken(ctx, rotated.AccessToken, testResource, now)
	require.NoError(t, err)
	require.Equal(t, retained, principal.Subject)
}

func TestMetadataUsesRFCWellKnownPathInsertion(t *testing.T) {
	_, app := newOAuthTestServer(t,
		"https://gowa.example.com/gowa",
		"https://gowa.example.com/gowa/mcp",
	)

	resp, err := app.Test(httptest.NewRequest("GET", "/.well-known/oauth-authorization-server/gowa", nil))
	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)

	var authMetadata map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&authMetadata))
	assert.Equal(t, "https://gowa.example.com/gowa", authMetadata["issuer"])
	assert.Equal(t, "https://gowa.example.com/gowa/oauth/authorize", authMetadata["authorization_endpoint"])
	assert.Equal(t, "https://gowa.example.com/gowa/oauth/token", authMetadata["token_endpoint"])
	assert.Equal(t, "https://gowa.example.com/gowa/oauth/revoke", authMetadata["revocation_endpoint"])
	assert.Equal(t, []any{"none"}, authMetadata["revocation_endpoint_auth_methods_supported"])
	assert.Equal(t, "https://gowa.example.com/gowa/oauth/register", authMetadata["registration_endpoint"])
	assert.Equal(t, []any{"S256"}, authMetadata["code_challenge_methods_supported"])
	assert.Equal(t, true, authMetadata["authorization_response_iss_parameter_supported"])
	_, claimsCIMD := authMetadata["client_id_metadata_document_supported"]
	assert.False(t, claimsCIMD, "DCR compatibility must not claim unimplemented CIMD support")

	resp, err = app.Test(httptest.NewRequest("GET", "/.well-known/oauth-protected-resource/gowa/mcp", nil))
	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)

	var resourceMetadata map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&resourceMetadata))
	assert.Equal(t, "https://gowa.example.com/gowa/mcp", resourceMetadata["resource"])
	assert.Equal(t, []any{"https://gowa.example.com/gowa"}, resourceMetadata["authorization_servers"])
}

func TestDynamicClientRegistrationRequiresSafeExactRedirects(t *testing.T) {
	_, app := newOAuthTestServer(t, testIssuer, testResource)

	register := func(body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest("POST", "/oauth/register", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		var payload map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&payload))
		return resp.StatusCode, payload
	}

	status, payload := register(`{"client_name":"Claude","redirect_uris":["https://claude.ai/api/mcp/auth_callback"],"application_type":"web","token_endpoint_auth_method":"none"}`)
	assert.Equal(t, fiber.StatusCreated, status)
	assert.NotEmpty(t, payload["client_id"])
	assert.Equal(t, "none", payload["token_endpoint_auth_method"])

	status, payload = register(`{"client_name":"Bad","redirect_uris":["http://evil.example/callback"],"application_type":"web","token_endpoint_auth_method":"none"}`)
	assert.Equal(t, fiber.StatusBadRequest, status)
	assert.Equal(t, "invalid_redirect_uri", payload["error"])
}

func TestDynamicClientRegistrationReturnsActualFixedCapabilities(t *testing.T) {
	_, app := newOAuthTestServer(t, testIssuer, testResource)
	body := `{"client_name":"Fixed capabilities","redirect_uris":["https://example.com/callback"],"grant_types":["authorization_code"],"response_types":["code"]}`
	req := httptest.NewRequest("POST", "/oauth/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	require.Equal(t, fiber.StatusCreated, resp.StatusCode)

	var registration map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&registration))
	assert.Equal(t, []any{"authorization_code", "refresh_token"}, registration["grant_types"])
	assert.Equal(t, []any{"code"}, registration["response_types"])
}

func TestAuthorizationCodeFlowBearerAndBasicFallback(t *testing.T) {
	srv, app := newOAuthTestServer(t, testIssuer, testResource)
	clientID := registerTestClient(t, app)

	verifier := strings.Repeat("a", 43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authorizeQuery := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {testRedirect},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"resource":              {testResource},
		"scope":                 {"mcp"},
		"state":                 {"state-123"},
	}

	resp, err := app.Test(httptest.NewRequest("GET", "/oauth/authorize?"+authorizeQuery.Encode(), nil))
	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	loginBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(loginBody), "Authorize Claude")
	assert.Contains(t, string(loginBody), "After authorization, you'll continue to <strong>claude.ai</strong>.")
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	assert.Contains(t, resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'")
	assert.Contains(t, resp.Header.Get("Content-Security-Policy"), "form-action 'self' https://claude.ai;")

	loginForm := authorizeQuery
	loginForm.Set("username", "user")
	loginForm.Set("password", "secret")
	loginForm["grant_scope"] = []string{ScopeRead, ScopeSend}
	loginForm.Set("all_devices", "1")
	resp = authorizeWithConsent(t, app, loginForm)
	require.Equal(t, fiber.StatusFound, resp.StatusCode)

	callback, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	code := callback.Query().Get("code")
	require.NotEmpty(t, code)
	assert.Equal(t, "state-123", callback.Query().Get("state"))
	assert.Equal(t, testIssuer, callback.Query().Get("iss"))

	tokens := exchangeTestCode(t, app, clientID, code, verifier, testResource)
	require.NotEmpty(t, tokens.AccessToken)
	require.NotEmpty(t, tokens.RefreshToken)
	assert.Equal(t, "Bearer", tokens.TokenType)
	assert.Positive(t, tokens.ExpiresIn)
	assert.Equal(t, "whatsapp:read whatsapp:send", tokens.Scope)

	protected := app.Group("", srv.MCPAuthMiddleware(func(username, password string) bool {
		return username == "user" && password == "secret"
	}))
	protected.Post("/mcp", adaptor.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "user", MCPSubject(r.Context()))
		grant, ok := MCPGrant(r.Context())
		if r.Header.Get("Authorization") != "" && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			assert.True(t, ok)
			assert.Equal(t, Grant{Scopes: []string{ScopeRead, ScopeSend}}, grant)
		} else {
			assert.False(t, ok, "Basic Auth keeps full access")
		}
		w.WriteHeader(http.StatusNoContent)
	})))

	bearerReq := httptest.NewRequest("POST", "/mcp", nil)
	bearerReq.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
	resp, err = app.Test(bearerReq)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusNoContent, resp.StatusCode)

	basicReq := httptest.NewRequest("POST", "/mcp", nil)
	basicReq.SetBasicAuth("user", "secret")
	resp, err = app.Test(basicReq)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusNoContent, resp.StatusCode)

	resp, err = app.Test(httptest.NewRequest("POST", "/mcp", nil))
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("WWW-Authenticate"), `Bearer resource_metadata="https://gowa.example.com/.well-known/oauth-protected-resource/mcp"`)
}

func TestTokenExchangeRejectsWrongResourceAndCodeReplay(t *testing.T) {
	srv, app := newOAuthTestServer(t, testIssuer, testResource)
	clientID := registerTestClient(t, app)
	code, verifier := authorizeTestClient(t, app, clientID)

	bad := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"redirect_uri":  {testRedirect},
		"code_verifier": {verifier},
		"resource":      {"https://gowa.example.com/other"},
	}
	resp := postForm(t, app, "/oauth/token", bad)
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	assertOAuthError(t, resp, "invalid_target")

	delete(bad, "resource")
	resp = postForm(t, app, "/oauth/token", bad)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	var tokens tokenResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&tokens))
	assert.NotEmpty(t, tokens.AccessToken)
	assert.NotEmpty(t, tokens.RefreshToken)

	protected := app.Group("", srv.MCPAuthMiddleware(nil))
	protected.Post("/oauth-resource-test", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) })
	bearerReq := httptest.NewRequest("POST", "/oauth-resource-test", nil)
	bearerReq.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
	resp, err := app.Test(bearerReq)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusNoContent, resp.StatusCode)

	replay := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"redirect_uri":  {testRedirect},
		"code_verifier": {verifier},
		"resource":      {testResource},
	}
	// A bad PKCE verifier must not be enough to revoke the legitimate grant.
	replay.Set("code_verifier", strings.Repeat("c", 43))
	resp = postForm(t, app, "/oauth/token", replay)
	assertOAuthError(t, resp, "invalid_grant")
	_, err = srv.store.validateAccessToken(t.Context(), tokens.AccessToken, testResource, srv.now())
	require.NoError(t, err)

	// Even after the code expires, verified reuse must revoke its descendants.
	later := srv.now().Add(codeTTL + time.Minute)
	srv.now = func() time.Time { return later }
	replay.Set("code_verifier", verifier)
	resp = postForm(t, app, "/oauth/token", replay)
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	assertOAuthError(t, resp, "invalid_grant")
	_, err = srv.store.validateAccessToken(t.Context(), tokens.AccessToken, testResource, later)
	require.ErrorIs(t, err, ErrInvalidToken)
	_, err = srv.store.rotateRefreshToken(t.Context(), RefreshExchange{ClientID: clientID, RefreshToken: tokens.RefreshToken}, later, accessTokenTTL, refreshTokenTTL)
	require.ErrorIs(t, err, ErrRefreshReuse)
}

func TestRevokeOnlyMatchingClientGrant(t *testing.T) {
	srv, app := newOAuthTestServer(t, testIssuer, testResource)
	clientID := registerTestClient(t, app)
	issue := func() tokenResponse {
		code, verifier := authorizeTestClient(t, app, clientID)
		return exchangeTestCode(t, app, clientID, code, verifier, testResource)
	}
	one, two := issue(), issue()
	revoke := func(client, token string) {
		t.Helper()
		resp := postForm(t, app, "/oauth/revoke", url.Values{"client_id": {client}, "token": {token}})
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		require.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
		require.NoError(t, resp.Body.Close())
	}
	resp := postForm(t, app, "/oauth/revoke", url.Values{"client_id": {clientID}})
	require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	assertOAuthError(t, resp, "invalid_request")
	revoke(registerTestClient(t, app), one.AccessToken)
	revoke(clientID, "unknown")
	_, err := srv.store.validateAccessToken(t.Context(), one.AccessToken, testResource, srv.now())
	require.NoError(t, err)
	revoke(clientID, one.RefreshToken)
	revoke(clientID, one.RefreshToken)
	_, err = srv.store.validateAccessToken(t.Context(), one.AccessToken, testResource, srv.now())
	require.ErrorIs(t, err, ErrInvalidToken)
	_, err = srv.store.validateAccessToken(t.Context(), two.AccessToken, testResource, srv.now())
	require.NoError(t, err)
	revoke(clientID, two.AccessToken)
	_, err = srv.store.rotateRefreshToken(t.Context(), RefreshExchange{ClientID: clientID, RefreshToken: two.RefreshToken}, srv.now(), accessTokenTTL, refreshTokenTTL)
	require.ErrorIs(t, err, ErrRefreshReuse)
}

func TestDeletingClientWithoutForeignKeysInvalidatesGrants(t *testing.T) {
	srv, app := newOAuthTestServer(t, testIssuer, testResource)
	clientID := registerTestClient(t, app)
	code, verifier := authorizeTestClient(t, app, clientID)
	tokens := exchangeTestCode(t, app, clientID, code, verifier, testResource)
	pending, verifier := authorizeTestClient(t, app, clientID)
	_, err := srv.store.db.ExecContext(t.Context(), "PRAGMA foreign_keys = OFF")
	require.NoError(t, err)
	_, err = srv.store.db.ExecContext(t.Context(), "DELETE FROM oauth_clients WHERE client_id = ?", clientID)
	require.NoError(t, err)
	_, err = srv.store.validateAccessToken(t.Context(), tokens.AccessToken, testResource, srv.now())
	require.ErrorIs(t, err, ErrInvalidToken)
	_, err = srv.store.rotateRefreshToken(t.Context(), RefreshExchange{ClientID: clientID, RefreshToken: tokens.RefreshToken}, srv.now(), accessTokenTTL, refreshTokenTTL)
	require.ErrorIs(t, err, ErrInvalidGrant)
	_, err = srv.store.exchangeAuthorizationCode(t.Context(), CodeExchange{ClientID: clientID, Code: pending, RedirectURI: testRedirect, CodeVerifier: verifier}, srv.now(), accessTokenTTL, refreshTokenTTL)
	require.ErrorIs(t, err, ErrInvalidGrant)
}

func TestRefreshRotationDetectsReuseAndRevokesFamily(t *testing.T) {
	srv, app := newOAuthTestServer(t, testIssuer, testResource)
	clientID := registerTestClient(t, app)
	code, verifier := authorizeTestClient(t, app, clientID)
	initial := exchangeTestCode(t, app, clientID, code, verifier, testResource)

	firstRefresh := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {initial.RefreshToken},
	}
	resp := postForm(t, app, "/oauth/token", firstRefresh)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	var rotated tokenResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&rotated))
	require.NotEmpty(t, rotated.AccessToken)
	require.NotEmpty(t, rotated.RefreshToken)
	assert.NotEqual(t, initial.RefreshToken, rotated.RefreshToken)

	resp = postForm(t, app, "/oauth/token", firstRefresh)
	require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	assertOAuthError(t, resp, "invalid_grant")

	protected := app.Group("", srv.MCPAuthMiddleware(nil))
	protected.Post("/mcp", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) })
	bearerReq := httptest.NewRequest("POST", "/mcp", nil)
	bearerReq.Header.Set("Authorization", "Bearer "+rotated.AccessToken)
	resp, err := app.Test(bearerReq)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode, "reuse must revoke access tokens in the refresh family")
}

func registerTestClient(t *testing.T, app *fiber.App) string {
	t.Helper()
	body := `{"client_name":"Claude","redirect_uris":["https://claude.ai/api/mcp/auth_callback"],"application_type":"web","token_endpoint_auth_method":"none"}`
	req := httptest.NewRequest("POST", "/oauth/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusCreated, resp.StatusCode)
	var payload struct {
		ClientID string `json:"client_id"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&payload))
	require.NotEmpty(t, payload.ClientID)
	return payload.ClientID
}

func authorizeTestClient(t *testing.T, app *fiber.App, clientID string) (string, string) {
	t.Helper()
	verifier := strings.Repeat("b", 43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	form := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {testRedirect},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"resource":              {testResource},
		"scope":                 {"mcp"},
		"state":                 {"state-123"},
		"username":              {"user"},
		"password":              {"secret"},
		"grant_scope":           SupportedScopes,
		"all_devices":           {"1"},
	}
	resp := authorizeWithConsent(t, app, form)
	require.Equal(t, fiber.StatusFound, resp.StatusCode)
	callback, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	code := callback.Query().Get("code")
	require.NotEmpty(t, code)
	return code, verifier
}

func exchangeTestCode(t *testing.T, app *fiber.App, clientID, code, verifier, resource string) tokenResponse {
	t.Helper()
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"redirect_uri":  {testRedirect},
		"code_verifier": {verifier},
		"resource":      {resource},
	}
	resp := postForm(t, app, "/oauth/token", form)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	var payload tokenResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&payload))
	return payload
}

var consentTokenPattern = regexp.MustCompile(`name="consent_token" value="([^"]+)"`)

// signIn submits the credentials step and returns the consent page's ticket.
func signIn(t *testing.T, app *fiber.App, form url.Values) string {
	t.Helper()
	resp := postForm(t, app, "/oauth/authorize", form)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	page, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	match := consentTokenPattern.FindSubmatch(page)
	require.NotNil(t, match, "consent page: %s", page)
	return string(match[1])
}

// authorizeWithConsent signs in, then submits the same form's grants on the
// consent step. A sign-in that does not reach the consent step is returned as is.
func authorizeWithConsent(t *testing.T, app *fiber.App, form url.Values) *http.Response {
	t.Helper()
	resp := postForm(t, app, "/oauth/authorize", form)
	if resp.StatusCode != fiber.StatusOK {
		return resp
	}
	page, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	match := consentTokenPattern.FindSubmatch(page)
	require.NotNil(t, match, "consent page: %s", page)
	consent := url.Values{}
	for key, values := range form {
		if key != "username" && key != "password" {
			consent[key] = values
		}
	}
	consent.Set("consent_token", string(match[1]))
	return postForm(t, app, "/oauth/authorize", consent)
}

func postForm(t *testing.T, app *fiber.App, path string, form url.Values) *http.Response {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	require.NoError(t, err)
	return resp
}

func assertOAuthError(t *testing.T, resp *http.Response, want string) {
	t.Helper()
	var payload map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&payload))
	assert.Equal(t, want, payload["error"])
}

func TestValidatePublicURLs(t *testing.T) {
	require.NoError(t, ValidatePublicURLs(testIssuer, testIssuer+"/mcp"))
	require.Error(t, ValidatePublicURLs(testIssuer, "https://other.example/mcp"))
	require.Error(t, ValidatePublicURLs("http://example.com", "http://example.com/mcp"))
}
