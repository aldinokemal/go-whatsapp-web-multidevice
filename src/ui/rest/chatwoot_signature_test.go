package rest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type signatureTestSender struct {
	domainSend.ISendUsecase
	sent []string
}

func (s *signatureTestSender) SendText(_ context.Context, req domainSend.MessageRequest) (domainSend.GenericResponse, error) {
	s.sent = append(s.sent, req.Message)
	return domainSend.GenericResponse{}, nil
}

// An agent reply follows the sending device's signature settings, and the
// global ones for whatever the device leaves unset.
func TestAgentReplyFollowsDeviceSignature(t *testing.T) {
	withChatwootWebhookSecret(t, "secret")
	on, off, dash := true, false, " - "
	const body = `{"id":77,"event":"message_created","message_type":"outgoing","content":"Hello",` +
		`"account":{"id":1},"sender":{"name":"Jane"},` +
		`"conversation":{"id":5,"inbox_id":2,"meta":{"sender":{"phone_number":"+628111111111"}}}}`

	for name, tt := range map[string]struct {
		global    bool
		signMsg   *bool
		delimiter *string
		want      string
	}{
		"unset inherits global on":           {global: true, want: "*Jane*\n\nHello"},
		"unset inherits global off":          {want: "Hello"},
		"device off beats global on":         {global: true, signMsg: &off, want: "Hello"},
		"device on beats global off":         {signMsg: &on, want: "*Jane*\n\nHello"},
		"delimiter alone":                    {global: true, delimiter: &dash, want: "*Jane* - Hello"},
		"delimiter does not turn signing on": {delimiter: &dash, want: "Hello"},
	} {
		t.Run(name, func(t *testing.T) {
			withSignConfig(t, tt.global, "\n\n")
			repo := &deviceWebhookTestRepo{count: 1, cfg: &domainChatStorage.ChatwootDeviceConfig{
				ID: 1, DeviceID: "dev", ChatwootURL: "https://chat.example.com", AccountID: 1, InboxID: 2,
				APIToken: "t", Enabled: true, SignMsg: tt.signMsg, SignDelimiter: tt.delimiter,
			}}
			chatwoot.InitClientRegistry(repo)
			t.Cleanup(func() { chatwoot.InitClientRegistry(nil) })
			dm := whatsapp.NewDeviceManager(nil, nil, nil)
			dm.AddDevice(whatsapp.NewDeviceInstance("dev", nil, nil))
			sender := &signatureTestSender{}
			handler := &ChatwootHandler{DeviceManager: dm, ChatStorageRepo: repo, SendUsecase: sender}
			app := fiber.New()
			app.Post("/chatwoot/webhook/:device_id", handler.HandleDeviceWebhook)

			resp, _ := doJSON(t, app, http.MethodPost, "/chatwoot/webhook/dev?secret=secret", body)
			require.Equal(t, fiber.StatusOK, resp.StatusCode)
			require.Equal(t, []string{tt.want}, sender.sent)
		})
	}
}

// The shared webhook delivers a reply on the stored row alone, also when the
// registry cannot build a client for it.
func TestDeviceSignatureAppliesWithoutUsableClient(t *testing.T) {
	withSignConfig(t, true, "\n\n")
	previousHosts := config.ChatwootAllowedHosts
	config.ChatwootAllowedHosts = []string{"other.example.com"}
	t.Cleanup(func() { config.ChatwootAllowedHosts = previousHosts })
	off := false
	repo := &deviceWebhookTestRepo{count: 1, cfg: &domainChatStorage.ChatwootDeviceConfig{
		ID: 1, DeviceID: "dev", ChatwootURL: "https://chat.example.com", AccountID: 1, InboxID: 2, APIToken: "t", Enabled: true, SignMsg: &off,
	}}
	chatwoot.InitClientRegistry(repo)
	t.Cleanup(func() { chatwoot.InitClientRegistry(nil) })
	handler := &ChatwootHandler{ChatStorageRepo: repo}
	require.Nil(t, handler.resolveChatwootForDevice("dev"))
	sign, _ := handler.chatwootSignature("dev")
	require.False(t, sign)
}

type unreadableSignatureRepo struct{ deviceWebhookTestRepo }

func (*unreadableSignatureRepo) GetChatwootDeviceConfigByIdentifier(string) (*domainChatStorage.ChatwootDeviceConfig, error) {
	return nil, errors.New("database is locked")
}

// The device may have switched its signature off, so an unreadable config must
// not fall back to the global setting.
func TestUnreadableDeviceSignatureSendsUnsigned(t *testing.T) {
	withSignConfig(t, true, "\n\n")
	handler := &ChatwootHandler{ChatStorageRepo: &unreadableSignatureRepo{}}
	sign, _ := handler.chatwootSignature("dev")
	require.False(t, sign)
}

func TestChatwootConfigSignatureFields(t *testing.T) {
	store := newFakeConfigStore()
	app := newConfigTestApp(t, store)
	put := func(fields string) string {
		t.Helper()
		resp, body := doJSON(t, app, http.MethodPut, "/devices/dev/chatwoot/config",
			`{"chatwoot_url":"https://203.0.113.10","account_id":1,"inbox_id":5,"api_token":"token"`+fields+`}`)
		require.Equal(t, fiber.StatusOK, resp.StatusCode, body)
		return body
	}

	body := put("")
	require.Contains(t, body, `"sign_msg":null`)
	require.Contains(t, body, `"sign_delimiter":null`)

	put(`,"sign_msg":false,"sign_delimiter":""`)
	require.Equal(t, false, *store.configs["dev"].SignMsg)
	require.Empty(t, *store.configs["dev"].SignDelimiter, "an empty delimiter is a value, not unset")

	put("") // omitted keeps the stored values
	require.Equal(t, false, *store.configs["dev"].SignMsg)
	require.Empty(t, *store.configs["dev"].SignDelimiter)

	put(`,"sign_msg":null,"sign_delimiter":null`)
	require.Nil(t, store.configs["dev"].SignMsg)
	require.Nil(t, store.configs["dev"].SignDelimiter)

	resp, _ := doJSON(t, app, http.MethodPut, "/devices/dev/chatwoot/config",
		`{"chatwoot_url":"https://203.0.113.10","account_id":1,"inbox_id":5,"sign_msg":"yes"}`)
	require.NotEqual(t, fiber.StatusOK, resp.StatusCode)
}

// slowReadStore holds every read until a second one arrives or a short wait is
// over, so two updates that are not serialized work on the same snapshot.
type slowReadStore struct {
	*fakeConfigStore
	mu    sync.Mutex
	reads chan struct{}
}

func (s *slowReadStore) GetChatwootDeviceConfig(deviceID string) (*domainChatStorage.ChatwootDeviceConfig, error) {
	s.mu.Lock()
	cfg, err := s.fakeConfigStore.GetChatwootDeviceConfig(deviceID)
	s.mu.Unlock()
	select {
	case s.reads <- struct{}{}:
	case <-s.reads:
	case <-time.After(100 * time.Millisecond):
	}
	return cfg, err
}

func (s *slowReadStore) SaveChatwootDeviceConfig(cfg *domainChatStorage.ChatwootDeviceConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fakeConfigStore.SaveChatwootDeviceConfig(cfg)
}

func TestConcurrentConfigUpdatesKeepEachOthersFields(t *testing.T) {
	store := &slowReadStore{fakeConfigStore: newFakeConfigStore(), reads: make(chan struct{})}
	store.configs["dev"] = &domainChatStorage.ChatwootDeviceConfig{
		ID: 1, DeviceID: "dev", ChatwootURL: "https://203.0.113.10", AccountID: 1, InboxID: 5, APIToken: "token", Enabled: true,
	}
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	dm.AddDevice(whatsapp.NewDeviceInstance("dev", nil, nil))
	app := fiber.New()
	app.Put("/devices/:device_id/chatwoot/config", (&ChatwootHandler{DeviceManager: dm, ChatStorageRepo: store}).UpsertChatwootConfig)

	var updates sync.WaitGroup
	for _, field := range []string{`"sign_msg":false`, `"sign_delimiter":": "`} {
		updates.Go(func() {
			req := httptest.NewRequest(http.MethodPut, "/devices/dev/chatwoot/config",
				strings.NewReader(`{"chatwoot_url":"https://203.0.113.10","account_id":1,"inbox_id":5,`+field+`}`))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			if assert.NoError(t, err) {
				assert.Equal(t, fiber.StatusOK, resp.StatusCode)
				resp.Body.Close()
			}
		})
	}
	updates.Wait()
	saved := store.configs["dev"]
	require.NotNil(t, saved.SignMsg)
	require.NotNil(t, saved.SignDelimiter)
}
