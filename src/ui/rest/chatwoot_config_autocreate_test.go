package rest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
)

const (
	autoCreateWebhookBase = "https://gowa.example/chatwoot/webhook"
	chatwootConfigPath    = "/devices/dev/chatwoot/config"
)

// Keep the fake's responses independent of the Go client's JSON tags.
type fakeInboxChatwoot struct {
	mu      sync.Mutex
	url     string
	list    string
	created string
	status  int
	methods []string
	request string
}

func newFakeInboxChatwoot(t *testing.T) *fakeInboxChatwoot {
	t.Helper()
	withAutoCreateConfig(t)
	f := &fakeInboxChatwoot{list: `{"payload":[]}`, created: `{"id":41,"secret":"inbox-signing-secret"}`}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.methods = append(f.methods, r.Method)
		if r.URL.Path != "/api/v1/accounts/7/inboxes" || r.Header.Get("api-access-token") != "admin-token" {
			t.Errorf("unexpected Chatwoot path or token on %s", r.URL.Path)
		}
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		if r.Method == http.MethodGet {
			io.WriteString(w, f.list)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		f.request = string(body)
		io.WriteString(w, f.created)
	}))
	t.Cleanup(server.Close)
	f.url = server.URL
	return f
}

func withAutoCreateConfig(t *testing.T) {
	t.Helper()
	oldHosts, oldWebhook := config.ChatwootAllowedHosts, config.ChatwootWebhookURL
	config.ChatwootAllowedHosts, config.ChatwootWebhookURL = []string{"127.0.0.1"}, autoCreateWebhookBase
	t.Cleanup(func() { config.ChatwootAllowedHosts, config.ChatwootWebhookURL = oldHosts, oldWebhook })
}

func autoCreateBody(url string, extra string) string {
	return `{"chatwoot_url":"` + url + `","account_id":7,"api_token":"admin-token","auto_create":true` + extra + `}`
}

func TestChatwootConfigAutoCreateCreatesDeviceInbox(t *testing.T) {
	cw := newFakeInboxChatwoot(t)
	cw.list = `{"payload":[
		{"id":3,"channel_type":"Channel::Api","name":"WhatsApp dev","webhook_url":"https://gowa.example/chatwoot/webhook/other"},
		{"id":4,"channel_type":"Channel::Whatsapp","webhook_url":"https://gowa.example/chatwoot/webhook/dev"}
	]}`
	store := newFakeConfigStore()
	app := newConfigTestApp(t, store)
	resp, body := doJSON(t, app, http.MethodPut, chatwootConfigPath, autoCreateBody(cw.url, ""))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.JSONEq(t, `{"name":"WhatsApp dev","channel":{"type":"api","webhook_url":"https://gowa.example/chatwoot/webhook/dev"}}`, cw.request)
	require.Contains(t, body, `"inbox_created":true`)
	require.Contains(t, body, `"webhook_secret_set":true`)
	require.NotContains(t, body, "admin-token")
	require.NotContains(t, body, "inbox-signing-secret")
	require.True(t, store.configs["dev"].Enabled)

	// A later update keeps the binding without making another request.
	resp, body = doJSON(t, app, http.MethodPut, chatwootConfigPath, `{"chatwoot_url":"`+cw.url+`","account_id":7,"auto_create":true,"enabled":false}`)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.NotContains(t, body, "inbox_created")
	require.Equal(t, []string{"GET", "POST"}, cw.methods)
	cfg := store.configs["dev"]
	require.Equal(t, 41, cfg.InboxID)
	require.Equal(t, 7, cfg.AccountID)
	require.Equal(t, "inbox-signing-secret", cfg.WebhookSecret)
	require.False(t, cfg.Enabled)
}

func TestChatwootConfigAutoCreateCustomNameAndSecret(t *testing.T) {
	cw := newFakeInboxChatwoot(t)
	config.ChatwootWebhookURL = "HTTPS://gowa.example/chatwoot/webhook?secret=private"
	store := newFakeConfigStore()
	resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, chatwootConfigPath, autoCreateBody(cw.url, `,"inbox_name":"  Sales  ","webhook_secret":"operator-secret"`))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.JSONEq(t, `{"name":"Sales","channel":{"type":"api","webhook_url":"https://gowa.example/chatwoot/webhook/dev"}}`, cw.request)
	require.Equal(t, "operator-secret", store.configs["dev"].WebhookSecret)
}

func TestChatwootConfigAutoCreateReusesDeviceInbox(t *testing.T) {
	cw := newFakeInboxChatwoot(t)
	cw.list = `{"payload":[{"id":9,"name":"Renamed","channel_type":"Channel::Api","webhook_url":"https://gowa.example/chatwoot/webhook/dev/","secret":"kept-secret"}]}`
	store := newFakeConfigStore()
	resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, chatwootConfigPath, autoCreateBody(cw.url, ""))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Equal(t, []string{"GET"}, cw.methods)
	require.Equal(t, 9, store.configs["dev"].InboxID)
	require.Equal(t, "kept-secret", store.configs["dev"].WebhookSecret)
	require.Contains(t, body, `"inbox_created":false`)
}

func TestChatwootConfigAutoCreateConcurrentSaves(t *testing.T) {
	cw := newFakeInboxChatwoot(t)
	store := newFakeConfigStore()
	app := newConfigTestApp(t, store)
	// Release the PUTs together. A second lookup always sees the empty
	// list, so only a fresh read of the persisted binding prevents duplicates.
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			req := httptest.NewRequest(http.MethodPut, chatwootConfigPath, strings.NewReader(autoCreateBody(cw.url, "")))
			req.Header.Set("Content-Type", "application/json")
			<-start
			resp, err := app.Test(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"inbox_id":41`) {
				t.Errorf("save: status %d, body %s, error %v", resp.StatusCode, body, err)
			}
		})
	}
	close(start)
	wg.Wait()
	require.Equal(t, []string{"GET", "POST"}, cw.methods)
	require.Equal(t, 41, store.configs["dev"].InboxID)
}

func TestChatwootConfigAutoCreateMissingSecret(t *testing.T) {
	cw := newFakeInboxChatwoot(t)
	cw.created = `{"id":9,"secret":" "}`
	store := newFakeConfigStore()
	app := newConfigTestApp(t, store)
	resp, body := doJSON(t, app, http.MethodPut, chatwootConfigPath, autoCreateBody(cw.url, ""))
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	require.Contains(t, body, "CHATWOOT_UNAUTHORIZED")
	require.Empty(t, store.configs)

	// A retry finds the inbox even if the first save failed. Its secret
	// may be redacted and the previous destination's secret must not carry over.
	cw.list = `{"payload":[{"id":9,"channel_type":"Channel::Api","webhook_url":"https://gowa.example/chatwoot/webhook/dev"}]}`
	old := &domain.ChatwootDeviceConfig{ID: 1, DeviceID: "dev", AccountID: 2, InboxID: 3, ChatwootURL: cw.url, WebhookSecret: "other-secret"}
	store.configs["dev"] = old
	resp, body = doJSON(t, app, http.MethodPut, chatwootConfigPath, autoCreateBody(cw.url, ""))
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	require.Contains(t, body, "CHATWOOT_UNAUTHORIZED")
	require.Equal(t, old, store.configs["dev"])
	resp, body = doJSON(t, app, http.MethodPut, chatwootConfigPath, autoCreateBody(cw.url, `,"webhook_secret":"explicit"`))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Equal(t, "explicit", store.configs["dev"].WebhookSecret)
	require.Equal(t, []string{"GET", "POST", "GET", "GET"}, cw.methods)
}

func TestChatwootConfigAutoCreateLateLink(t *testing.T) {
	withAutoCreateConfig(t)
	f := newWebhookBindingFixture(t)
	f.app.Put("/devices/:device_id/chatwoot/config", f.handler.UpsertChatwootConfig)
	require.NoError(t, f.manager.AddDevice(whatsapp.NewDeviceInstance("dev", nil, f.repo)))
	original := &domain.ChatwootDeviceConfig{DeviceID: "dev", ChatwootURL: "https://old.example", AccountID: 1, InboxID: 5, APIToken: "old-token"}
	f.save(t, original)
	cw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := f.repo.UpsertChatwootMessageLink(&domain.ChatwootMessageLink{DeviceID: "dev", WhatsAppMessageID: "during-lookup", ChatwootConfigID: original.ID}); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"payload":[{"id":9,"channel_type":"Channel::Api","webhook_url":"https://gowa.example/chatwoot/webhook/dev","secret":"new"}]}`)
	}))
	defer cw.Close()
	resp, body := doJSON(t, f.app, http.MethodPut, chatwootConfigPath, autoCreateBody(cw.URL, ""))
	require.Equal(t, http.StatusConflict, resp.StatusCode, body)
	require.Contains(t, body, "CONFIG_HAS_LINKED_CONVERSATIONS")
	cfg, err := f.repo.GetChatwootDeviceConfig("dev")
	require.NoError(t, err)
	require.Equal(t, original.ChatwootURL, cfg.ChatwootURL)
}

func TestChatwootConfigAutoCreateRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, extra, base string
		status, want      int
		code              string
	}{
		{"blank secret", `,"webhook_secret":" "`, autoCreateWebhookBase, 0, 400, "VALIDATION_ERROR"},
		{"negative id", `,"inbox_id":-1`, autoCreateWebhookBase, 0, 400, "VALIDATION_ERROR"},
		{"missing webhook", "", "", 0, 400, "WEBHOOK_URL_REQUIRED"},
		{"missing host", "", "https:///chatwoot/webhook", 0, 400, "WEBHOOK_URL_REQUIRED"},
		{"invalid scheme", "", "ftp://gowa.example/hook", 0, 400, "WEBHOOK_URL_REQUIRED"},
		{"unauthorized", "", autoCreateWebhookBase, 401, 400, "CHATWOOT_UNAUTHORIZED"},
		{"forbidden", "", autoCreateWebhookBase, 403, 400, "CHATWOOT_UNAUTHORIZED"},
		{"unavailable", "", autoCreateWebhookBase, 500, 502, "CHATWOOT_UNAVAILABLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cw := newFakeInboxChatwoot(t)
			withChatwootWebhookSecret(t, "")
			config.ChatwootWebhookURL = tc.base
			cw.status = tc.status
			store := newFakeConfigStore()
			resp, body := doJSON(t, newConfigTestApp(t, store), http.MethodPut, chatwootConfigPath, autoCreateBody(cw.url, tc.extra))
			require.Equal(t, tc.want, resp.StatusCode, body)
			require.Contains(t, body, tc.code)
			require.NotContains(t, body, "admin-token")
			require.Empty(t, store.configs)
			if tc.status == 0 {
				require.Empty(t, cw.methods)
			}
		})
	}
}

func TestChatwootConfigAutoCreateGuards(t *testing.T) {
	cw := newFakeInboxChatwoot(t)
	store := newFakeConfigStore()
	app := newConfigTestApp(t, store)
	resp, body := doJSON(t, app, http.MethodPut, chatwootConfigPath, `{"chatwoot_url":"`+cw.url+`","account_id":7,"api_token":"admin-token"}`)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	require.Empty(t, store.configs)
	resp, body = doJSON(t, app, http.MethodPut, chatwootConfigPath, autoCreateBody(cw.url, `,"inbox_id":5`))
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.NotContains(t, body, "inbox_created")

	store.configs["dev"].ChatwootURL = "https://203.0.113.10"
	for _, token := range []string{"", "****oken"} {
		resp, body = doJSON(t, app, http.MethodPut, chatwootConfigPath, `{"chatwoot_url":"`+cw.url+`","account_id":7,"auto_create":true,"api_token":"`+token+`"}`)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	}
	store.linkCount[store.configs["dev"].ID] = 3
	resp, body = doJSON(t, app, http.MethodPut, chatwootConfigPath, autoCreateBody(cw.url, ""))
	require.Equal(t, http.StatusConflict, resp.StatusCode, body)
	require.Equal(t, 5, store.configs["dev"].InboxID)
	require.Empty(t, cw.methods)
}

func TestChatwootConfigAutoCreateRejectsDotSegments(t *testing.T) {
	cw := newFakeInboxChatwoot(t)
	for _, id := range []string{".", ".."} {
		cfg := &domain.ChatwootDeviceConfig{DeviceID: id, ChatwootURL: cw.url}
		_, refusal := provisionDeviceInbox(cfg, chatwootConfigRequest{AutoCreate: true}, "")
		require.NotNil(t, refusal)
		require.Equal(t, "VALIDATION_ERROR", refusal.Code)
	}
	require.Empty(t, cw.methods)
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
