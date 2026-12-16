package rest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/require"
)

const autoCreateWebhookBase = "https://gowa.example/chatwoot/webhook"

// fakeInboxChatwoot is a Chatwoot account that answers the inbox list and
// create calls and records what GOWA sent.
type fakeInboxChatwoot struct {
	mu      sync.Mutex
	server  *httptest.Server
	inboxes []map[string]any
	status  int // non-zero answers every call with this status
	lists   int
	creates []map[string]any
	tokens  []string
}

func newFakeInboxChatwoot(t *testing.T) *fakeInboxChatwoot {
	t.Helper()
	f := &fakeInboxChatwoot{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.tokens = append(f.tokens, r.Header.Get("api-access-token"))
		if r.URL.Path != "/api/v1/accounts/7/inboxes" {
			http.NotFound(w, r)
			return
		}
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			f.lists++
			_ = json.NewEncoder(w).Encode(map[string]any{"payload": f.inboxes})
		case http.MethodPost:
			var body map[string]any
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			f.creates = append(f.creates, body)
			channel, _ := body["channel"].(map[string]any)
			inbox := map[string]any{
				"id": 40 + len(f.creates), "name": body["name"], "channel_type": "Channel::Api",
				"webhook_url": channel["webhook_url"], "secret": "inbox-signing-secret", "inbox_identifier": "ident",
			}
			f.inboxes = append(f.inboxes, inbox)
			_ = json.NewEncoder(w).Encode(inbox)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeInboxChatwoot) calls() (lists, creates int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists, len(f.creates)
}

// withAutoCreateConfig allows the local fake Chatwoot as a per-device
// destination and sets the public webhook base, restoring both afterwards.
func withAutoCreateConfig(t *testing.T, webhookBase string) {
	t.Helper()
	oldHosts, oldWebhook := config.ChatwootAllowedHosts, config.ChatwootWebhookURL
	config.ChatwootAllowedHosts, config.ChatwootWebhookURL = []string{"127.0.0.1"}, webhookBase
	t.Cleanup(func() { config.ChatwootAllowedHosts, config.ChatwootWebhookURL = oldHosts, oldWebhook })
}

func autoCreateBody(url string, extra string) string {
	return `{"chatwoot_url":"` + url + `","account_id":7,"api_token":"admin-token","auto_create":true` + extra + `}`
}

func TestChatwootConfigAutoCreateCreatesDeviceInbox(t *testing.T) {
	withAutoCreateConfig(t, autoCreateWebhookBase)
	cw := newFakeInboxChatwoot(t)
	cw.inboxes = []map[string]any{
		// Same default name but another device's webhook: never reused.
		{"id": 3, "name": "WhatsApp dev", "channel_type": "Channel::Api", "webhook_url": autoCreateWebhookBase + "/other"},
	}
	store := newFakeConfigStore()

	resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config", autoCreateBody(cw.server.URL, ""))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)

	require.Len(t, cw.creates, 1)
	require.Equal(t, "WhatsApp dev", cw.creates[0]["name"])
	require.Equal(t, map[string]any{"type": "api", "webhook_url": autoCreateWebhookBase + "/dev"}, cw.creates[0]["channel"])
	for _, token := range cw.tokens {
		require.Equal(t, "admin-token", token)
	}

	stored := store.configs["dev"]
	require.NotNil(t, stored)
	require.Equal(t, 41, stored.InboxID)
	require.Equal(t, 7, stored.AccountID)
	require.Equal(t, "inbox-signing-secret", stored.WebhookSecret)
	require.True(t, stored.Enabled)

	require.Contains(t, body, `"inbox_created":true`)
	require.Contains(t, body, `"webhook_secret_set":true`)
	require.NotContains(t, body, "inbox-signing-secret")
	require.NotContains(t, body, "admin-token")
}

func TestChatwootConfigAutoCreateUsesInboxName(t *testing.T) {
	withAutoCreateConfig(t, autoCreateWebhookBase)
	cw := newFakeInboxChatwoot(t)
	store := newFakeConfigStore()

	resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config",
		autoCreateBody(cw.server.URL, `,"inbox_name":"  CS Cabang Garut  "`))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Len(t, cw.creates, 1)
	require.Equal(t, "CS Cabang Garut", cw.creates[0]["name"])
}

func TestChatwootConfigAutoCreateReusesDeviceInbox(t *testing.T) {
	withAutoCreateConfig(t, autoCreateWebhookBase)
	cw := newFakeInboxChatwoot(t)
	// A save that created the inbox but failed before GOWA stored it: the
	// inbox already points at this device's webhook, so it is reused.
	cw.inboxes = []map[string]any{
		{"id": 9, "name": "Renamed by an agent", "channel_type": "Channel::Api", "webhook_url": autoCreateWebhookBase + "/dev/", "secret": "kept-secret"},
	}
	store := newFakeConfigStore()

	resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config", autoCreateBody(cw.server.URL, ""))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	lists, creates := cw.calls()
	require.Equal(t, 1, lists)
	require.Zero(t, creates)
	require.Equal(t, 9, store.configs["dev"].InboxID)
	require.Equal(t, "kept-secret", store.configs["dev"].WebhookSecret)
	require.Contains(t, body, `"inbox_created":false`)
}

func TestChatwootConfigAutoCreateIgnoresNonAPIInbox(t *testing.T) {
	withAutoCreateConfig(t, autoCreateWebhookBase)
	cw := newFakeInboxChatwoot(t)
	cw.inboxes = []map[string]any{
		{"id": 9, "name": "WhatsApp dev", "channel_type": "Channel::Whatsapp", "webhook_url": autoCreateWebhookBase + "/dev"},
	}
	store := newFakeConfigStore()

	resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config", autoCreateBody(cw.server.URL, ""))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Len(t, cw.creates, 1)
	require.Equal(t, 41, store.configs["dev"].InboxID)
}

func TestChatwootConfigAutoCreateResaveKeepsInbox(t *testing.T) {
	withAutoCreateConfig(t, autoCreateWebhookBase)
	cw := newFakeInboxChatwoot(t)
	store := newFakeConfigStore()
	app := newConfigTestApp(t, store)

	resp, body := doJSON(t, app, http.MethodPut, "/devices/dev/chatwoot/config", autoCreateBody(cw.server.URL, ""))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)

	// Saving again (for example to disable it) with auto_create and no
	// inbox_id keeps the bound inbox and never calls Chatwoot.
	resp, body = doJSON(t, app, http.MethodPut, "/devices/dev/chatwoot/config",
		`{"chatwoot_url":"`+cw.server.URL+`","account_id":7,"auto_create":true,"enabled":false}`)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	lists, creates := cw.calls()
	require.Equal(t, 1, lists)
	require.Equal(t, 1, creates)
	require.Equal(t, 41, store.configs["dev"].InboxID)
	require.False(t, store.configs["dev"].Enabled)
	require.Equal(t, "inbox-signing-secret", store.configs["dev"].WebhookSecret)
	require.NotContains(t, body, "inbox_created")
}

func TestChatwootConfigAutoCreateExplicitSecretWins(t *testing.T) {
	withAutoCreateConfig(t, autoCreateWebhookBase)
	cw := newFakeInboxChatwoot(t)
	store := newFakeConfigStore()

	resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config",
		autoCreateBody(cw.server.URL, `,"webhook_secret":"operator-secret"`))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Equal(t, "operator-secret", store.configs["dev"].WebhookSecret)
}

func TestChatwootConfigAutoCreateRefusals(t *testing.T) {
	t.Run("inbox id still required without auto_create", func(t *testing.T) {
		withAutoCreateConfig(t, autoCreateWebhookBase)
		cw := newFakeInboxChatwoot(t)
		store := newFakeConfigStore()
		resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config",
			`{"chatwoot_url":"`+cw.server.URL+`","account_id":7,"api_token":"admin-token"}`)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
		require.Contains(t, body, "INVALID_REQUEST")
		require.Empty(t, cw.tokens)
		require.Empty(t, store.configs)
	})

	t.Run("negative inbox id", func(t *testing.T) {
		withAutoCreateConfig(t, autoCreateWebhookBase)
		cw := newFakeInboxChatwoot(t)
		store := newFakeConfigStore()
		resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config",
			autoCreateBody(cw.server.URL, `,"inbox_id":-1`))
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
		require.Empty(t, cw.tokens)
	})

	t.Run("no public webhook url", func(t *testing.T) {
		withAutoCreateConfig(t, "")
		cw := newFakeInboxChatwoot(t)
		store := newFakeConfigStore()
		resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config", autoCreateBody(cw.server.URL, ""))
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
		require.Contains(t, body, "WEBHOOK_URL_REQUIRED")
		require.Empty(t, cw.tokens)
		require.Empty(t, store.configs)
	})

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run("token refused "+http.StatusText(status), func(t *testing.T) {
			withAutoCreateConfig(t, autoCreateWebhookBase)
			cw := newFakeInboxChatwoot(t)
			cw.status = status
			store := newFakeConfigStore()
			resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config", autoCreateBody(cw.server.URL, ""))
			require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
			require.Contains(t, body, "CHATWOOT_UNAUTHORIZED")
			require.NotContains(t, body, "admin-token")
			require.Empty(t, store.configs)
		})
	}

	t.Run("chatwoot fails", func(t *testing.T) {
		withAutoCreateConfig(t, autoCreateWebhookBase)
		cw := newFakeInboxChatwoot(t)
		cw.status = http.StatusInternalServerError
		store := newFakeConfigStore()
		resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, "/devices/dev/chatwoot/config", autoCreateBody(cw.server.URL, ""))
		require.Equal(t, http.StatusBadGateway, resp.StatusCode, body)
		require.Contains(t, body, "CHATWOOT_UNAVAILABLE")
		require.Empty(t, store.configs)
	})

	t.Run("linked conversations block a rebind before chatwoot is called", func(t *testing.T) {
		withAutoCreateConfig(t, autoCreateWebhookBase)
		config.ChatwootAllowedHosts = []string{"127.0.0.1", "203.0.113.10"}
		cw := newFakeInboxChatwoot(t)
		store := newFakeConfigStore()
		app := newConfigTestApp(t, store)
		resp, body := doJSON(t, app, http.MethodPut, "/devices/dev/chatwoot/config",
			`{"chatwoot_url":"https://203.0.113.10","account_id":1,"inbox_id":5,"api_token":"old-token"}`)
		require.Equal(t, http.StatusOK, resp.StatusCode, body)
		store.linkCount[store.configs["dev"].ID] = 3

		resp, body = doJSON(t, app, http.MethodPut, "/devices/dev/chatwoot/config", autoCreateBody(cw.server.URL, ""))
		require.Equal(t, http.StatusConflict, resp.StatusCode, body)
		require.Empty(t, cw.tokens)
		require.Equal(t, 5, store.configs["dev"].InboxID)
	})
}

func TestDeviceInboxLabel(t *testing.T) {
	for jid, want := range map[string]string{
		"6281234567890:12@s.whatsapp.net":  "6281234567890",
		"6281234567890@s.whatsapp.net":     "6281234567890",
		"6281234567890.0:3@s.whatsapp.net": "6281234567890",
		"":                                 "dev",
		"@s.whatsapp.net":                  "dev",
	} {
		require.Equal(t, want, deviceInboxLabel("dev", jid), strings.TrimSpace(jid))
	}
}
