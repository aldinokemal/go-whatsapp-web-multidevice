package rest

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	storage "github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// addDeviceStubUsecase implements domainDevice.IDeviceUsecase by embedding the
// interface while recording the arguments actually received by AddDevice.
type addDeviceStubUsecase struct {
	domainDevice.IDeviceUsecase
	receivedPhone    string
	receivedDeviceID string
	receivedWebhook  *chatstorage.DeviceWebhookConfig
}

func (s *addDeviceStubUsecase) AddDevice(_ context.Context, req domainDevice.AddRequest) (*domainDevice.Device, error) {
	s.receivedDeviceID = req.DeviceID
	s.receivedWebhook = req.DeviceWebhookConfig
	return &domainDevice.Device{ID: req.DeviceID}, nil
}

func (s *addDeviceStubUsecase) LoginDevice(_ context.Context, _ string) (domainApp.LoginResponse, error) {
	return domainApp.LoginResponse{ImagePath: "statics/qrcode/scan-qr-dev1.png", Duration: 30 * time.Second}, nil
}

func newAddDeviceTestApp(service domainDevice.IDeviceUsecase) *fiber.App {
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestDevice(app, service, nil)
	return app
}

// Force logout between the status read and HTTP serialization. A second
// device lookup in the handler would now return a different identity.
type logoutAfterStatus struct {
	domainDevice.IDeviceUsecase
	slot *whatsapp.DeviceInstance
}

func (s logoutAfterStatus) GetStatus(ctx context.Context, id string) (domainApp.StatusResponse, error) {
	status, err := s.IDeviceUsecase.GetStatus(ctx, id)
	if status.IsLoggedIn {
		s.slot.ResetClient()
	}
	return status, err
}

func TestDeviceStatusBusinessBelongsToLoggedInAccount(t *testing.T) {
	manager := whatsapp.NewDeviceManager(nil, nil, nil)
	slot := whatsapp.NewDeviceInstance("sales", nil, nil)
	require.NoError(t, manager.AddDevice(slot))
	devices := usecase.NewDeviceService(manager, usecase.NewAppService(manager, nil), nil)
	app := newAddDeviceTestApp(logoutAfterStatus{devices, slot})
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	check := func(jid string, loggedIn, business bool) {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/devices/sales/status", nil))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var body struct{ Results map[string]any }
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		require.Equal(t, map[string]any{
			"device_id": "sales", "jid": jid, "is_connected": false,
			"is_logged_in": loggedIn, "is_business": business,
		}, body.Results)
	}
	check("", false, false)
	for _, account := range []struct {
		phone, platform, name string
		business              bool
	}{
		{"12025550101", "smba", "", true},
		{"12025550102", "iphone", "", false},
		{"12025550103", "smbi", "", true},
		{"12025550104", "android", "  ", false},
		{"12025550105", "unknown", "Test Shop", true},
		{"12025550106", "smb-unknown", "", false},
		{"12025550107", " SMB_ANDROID ", "", true},
		{"12025550108", "smb_ios", "", true},
	} {
		id := types.NewADJID(account.phone, 0, 3)
		device := &store.Device{ID: &id, Platform: account.platform, BusinessName: account.name}
		device.SetAllStores(&store.NoopStore{})
		client := whatsmeow.NewClient(device, nil)
		slot.SetClient(client)
		check(id.ToNonAD().String(), false, false)
		// Exercise the pinned client's login flag without opening a socket.
		client.DangerousInternals().HandleConnectSuccess(t.Context(), &waBinary.Node{})
		check(id.ToNonAD().String(), true, account.business)
		check("", false, false)
	}
}

// TestAddDevice_ForwardsFullWebhookConfig verifies that POST /devices accepts the
// complete webhook configuration (url, secret, events, insecure_skip_verify) that the
// device manager UI sends, instead of silently dropping everything but webhook_url.
func TestAddDevice_ForwardsFullWebhookConfig(t *testing.T) {
	stub := &addDeviceStubUsecase{}
	app := newAddDeviceTestApp(stub)

	body := `{
		"device_id": "dev1",
		"webhook_url": "https://hook.example.com",
		"webhook_secret": "s3cret",
		"webhook_events": "message,message.ack",
		"webhook_insecure_skip_verify": true
	}`
	req := httptest.NewRequest(http.MethodPost, "/devices", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	if stub.receivedDeviceID != "dev1" {
		t.Fatalf("expected device_id dev1, got %q", stub.receivedDeviceID)
	}
	cfg := stub.receivedWebhook
	if cfg == nil {
		t.Fatal("expected webhook config to be forwarded to the usecase, got nil")
	}
	if cfg.WebhookURL == nil || *cfg.WebhookURL != "https://hook.example.com" {
		t.Fatalf("expected webhook_url to be forwarded, got %v", cfg.WebhookURL)
	}
	if cfg.WebhookSecret != "s3cret" {
		t.Fatalf("expected webhook_secret to be forwarded, got %q", cfg.WebhookSecret)
	}
	if cfg.WebhookEvents != "message,message.ack" {
		t.Fatalf("expected webhook_events to be forwarded, got %q", cfg.WebhookEvents)
	}
	if !cfg.WebhookInsecureSkipVerify {
		t.Fatal("expected webhook_insecure_skip_verify to be forwarded as true")
	}
}

// TestAddDevice_NoWebhookFields verifies that a plain device creation without any
// webhook fields passes a nil config to the usecase.
func TestAddDevice_NoWebhookFields(t *testing.T) {
	stub := &addDeviceStubUsecase{}
	app := newAddDeviceTestApp(stub)

	req := httptest.NewRequest(http.MethodPost, "/devices", strings.NewReader(`{"device_id":"dev2"}`))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	if stub.receivedWebhook != nil {
		t.Fatalf("expected nil webhook config when no webhook fields sent, got %+v", stub.receivedWebhook)
	}

	var parsed struct {
		Results map[string]any `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if parsed.Results["id"] != "dev2" {
		t.Fatalf("expected result id dev2, got %v", parsed.Results["id"])
	}
}

// TestLoginDevice_QRLinkKeepsRequestPort verifies the QR link points back at the
// host:port the client connected to, so it stays reachable when the app is
// served on a non-default port.
func TestLoginDevice_QRLinkKeepsRequestPort(t *testing.T) {
	app := newAddDeviceTestApp(&addDeviceStubUsecase{})

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "http://172.168.0.101:3000/devices/dev1/login", nil))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	var parsed struct {
		Results map[string]any `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if parsed.Results["qr_duration"] != float64(30) {
		t.Fatalf("expected 30 seconds, got %v", parsed.Results["qr_duration"])
	}
	want := "http://172.168.0.101:3000/statics/qrcode/scan-qr-dev1.png"
	if parsed.Results["qr_link"] != want {
		t.Fatalf("expected qr_link %q, got %v", want, parsed.Results["qr_link"])
	}
}

func (s *addDeviceStubUsecase) LoginDeviceWithCode(_ context.Context, deviceID, phone string) (string, error) {
	s.receivedDeviceID = deviceID
	s.receivedPhone = phone
	return "TEST", nil
}

func TestRegisterDeviceFromForm(t *testing.T) {
	stub := &addDeviceStubUsecase{}
	app := newAddDeviceTestApp(stub)
	req := httptest.NewRequest(http.MethodPost, "/devices", strings.NewReader("device_id=sales&webhook_events=message"))
	req.Header.Set("Content-Type", fiber.MIMEApplicationForm)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "sales", stub.receivedDeviceID)
	require.NotNil(t, stub.receivedWebhook)
	require.Equal(t, "message", stub.receivedWebhook.WebhookEvents)
}

func TestPairingPhoneUsesRequestBody(t *testing.T) {
	stub := &addDeviceStubUsecase{}
	app := newAddDeviceTestApp(stub)
	app.Post("/devices/:device_id/login/code", (&Device{Service: stub}).LoginDeviceWithCode)
	const path = "/devices/sales/login/code?phone=1111"
	resp, _ := doJSON(t, app, http.MethodPost, path, `{"phone":"2222"}`)
	require.Equal(t, 200, resp.StatusCode)
	require.Equal(t, "2222", stub.receivedPhone)
	resp, _ = doJSON(t, app, http.MethodPost, path, "{")
	require.Equal(t, 400, resp.StatusCode)
	resp, _ = doJSON(t, app, http.MethodPost, path, "")
	require.Equal(t, 200, resp.StatusCode)
	require.Equal(t, "1111", stub.receivedPhone)
}

func TestDeviceRegistrationAndWebhookUpdates(t *testing.T) {
	db, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "slots.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := storage.NewStorageRepository(db)
	require.NoError(t, repo.InitializeSchema())
	dm := whatsapp.NewDeviceManager(nil, nil, repo)
	app := newAddDeviceTestApp(usecase.NewDeviceService(dm, nil, nil))
	const path = "/devices/sales/webhook"
	const registration = `{"device_id":"sales","proxy_url":"socks5://user:proxy-pass@localhost:1080","webhook_url":"https://a.test","webhook_secret":"private-signing-key","webhook_headers":{"Authorization":"Bearer test-token"},"webhook_insecure_skip_verify":true}`
	// A failed write must not leave a usable slot with default settings.
	_, err = db.Exec(`CREATE TRIGGER reject_slot BEFORE INSERT ON devices BEGIN SELECT RAISE(ABORT,'fixture failure'); END`)
	require.NoError(t, err)
	resp, body := doJSON(t, app, "POST", "/devices", registration)
	require.Equal(t, 500, resp.StatusCode, body)
	require.Empty(t, dm.ListDevices())
	_, err = db.Exec("DROP TRIGGER reject_slot")
	require.NoError(t, err)

	verify := func(method, url, payload string, secret, headers bool) map[string]any {
		t.Helper()
		resp, body := doJSON(t, app, method, url, payload)
		require.Equal(t, 200, resp.StatusCode, body)
		for _, key := range []string{"proxy-pass", "private-signing-key", "test-token", `"webhook_secret"`, `"webhook_headers"`} {
			require.NotContains(t, body, key)
		}
		var envelope struct {
			Results map[string]any `json:"results"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &envelope))
		require.Equal(t, secret, envelope.Results["webhook_secret_set"])
		require.Equal(t, headers, envelope.Results["webhook_headers_set"])
		return envelope.Results
	}
	added := verify("POST", "/devices", registration, true, true)
	require.Equal(t, "socks5://***@localhost:1080", added["proxy_url"])
	// A second process can see a persisted ID before loading it into memory.
	other := whatsapp.NewDeviceManager(nil, nil, repo)
	for _, server := range []*fiber.App{app, newAddDeviceTestApp(usecase.NewDeviceService(other, nil, nil))} {
		resp, body := doJSON(t, server, "POST", "/devices", `{"device_id":"sales"}`)
		require.Equal(t, http.StatusConflict, resp.StatusCode, body)
		require.Contains(t, body, "DEVICE_ALREADY_EXISTS")
	}
	require.Len(t, dm.ListDevices(), 1)
	require.Empty(t, other.ListDevices())
	proxy, err := repo.GetDeviceProxyURL("sales")
	require.NoError(t, err)
	require.Equal(t, "socks5://user:proxy-pass@localhost:1080", proxy)
	verify("GET", path, "", true, true)
	updated := verify("PATCH", path, `{"webhook_events":"message","webhook_insecure_skip_verify":false}`, true, true)
	require.Equal(t, false, updated["webhook_insecure_skip_verify"])
	config, err := repo.GetDeviceWebhookConfig(t.Context(), "sales")
	require.NoError(t, err)
	require.Equal(t, "private-signing-key", config.WebhookSecret)
	require.Equal(t, "Bearer test-token", config.WebhookHeaders["Authorization"])
	verify("PATCH", path, `{"webhook_url":"https://a.test","webhook_headers":{}}`, true, false)
	verify("PATCH", path, `{"webhook_secret":"","webhook_headers":{"X-Test":"test-token"}}`, false, true)
	verify("PATCH", path, `{"webhook_secret":"private-signing-key"}`, true, true)
	updated = verify("PATCH", path, `{"webhook_url":"https://b.test"}`, false, false)
	require.Equal(t, "message", updated["webhook_events"])
	verify("GET", path, "", false, false)
	for _, payload := range []string{`{}`, `{"webhook_url":"ftp://invalid.test"}`, `{"webhook_headers":{"Host":"example.test"}}`} {
		resp, _ = doJSON(t, app, "PATCH", path, payload)
		require.Equal(t, 400, resp.StatusCode)
	}
}
