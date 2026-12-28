package whatsapp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
)

// setWebhookDeliveryConfig sets the delivery settings for one test.
func setWebhookDeliveryConfig(t *testing.T, attempts int, headers map[string]string) {
	t.Helper()
	oldAttempts, oldHeaders, oldSecret := config.WhatsappWebhookMaxAttempts, config.WhatsappWebhookHeaders, config.WhatsappWebhookSecret
	config.WhatsappWebhookMaxAttempts, config.WhatsappWebhookHeaders = attempts, headers
	config.WhatsappWebhookSecret = "global-secret"
	t.Cleanup(func() {
		config.WhatsappWebhookMaxAttempts, config.WhatsappWebhookHeaders = oldAttempts, oldHeaders
		config.WhatsappWebhookSecret = oldSecret
	})
}

type headerCapture struct {
	mu      sync.Mutex
	headers []http.Header
	bodies  []string
}

func startHeaderServer(t *testing.T, statuses ...int) (*httptest.Server, *headerCapture) {
	t.Helper()
	capture := &headerCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capture.mu.Lock()
		idx := len(capture.headers)
		capture.headers = append(capture.headers, r.Header.Clone())
		capture.bodies = append(capture.bodies, string(body))
		capture.mu.Unlock()
		status := statuses[len(statuses)-1]
		if idx < len(statuses) {
			status = statuses[idx]
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, capture
}

func hmacHex(secret, msg string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestSubmitWebhookDeliveryHeaders(t *testing.T) {
	setWebhookDeliveryConfig(t, 3, map[string]string{"Authorization": "Bearer global"})
	srv, capture := startHeaderServer(t, http.StatusBadGateway, http.StatusOK)

	if err := submitWebhook(context.Background(), map[string]any{"event": "message"}, srv.URL, nil); err != nil {
		t.Fatalf("submitWebhook: %v", err)
	}
	if len(capture.headers) != 2 {
		t.Fatalf("requests = %d, want 2", len(capture.headers))
	}
	first, second := capture.headers[0], capture.headers[1]
	if first.Get("Authorization") != "Bearer global" {
		t.Errorf("global header missing: %v", first)
	}
	if id := first.Get("X-Webhook-Request-Id"); id == "" || id != second.Get("X-Webhook-Request-Id") {
		t.Errorf("request id must be set and stable across retries: %q vs %q", id, second.Get("X-Webhook-Request-Id"))
	}
	if first.Get("X-Webhook-Attempt") != "1" || second.Get("X-Webhook-Attempt") != "2" {
		t.Errorf("attempt headers = %q, %q", first.Get("X-Webhook-Attempt"), second.Get("X-Webhook-Attempt"))
	}
	if ts := first.Get("X-Webhook-Timestamp"); ts == "" || first.Get("X-Webhook-Signature-256") != "sha256="+hmacHex("global-secret", ts+"."+capture.bodies[0]) {
		t.Error("missing or incorrect first attempt timestamp signature")
	}
	ts := second.Get("X-Webhook-Timestamp")
	if want := "sha256=" + hmacHex("global-secret", ts+"."+capture.bodies[1]); second.Get("X-Webhook-Signature-256") != want {
		t.Errorf("timestamp signature = %q, want %q", second.Get("X-Webhook-Signature-256"), want)
	}
	if want := "sha256=" + hmacHex("global-secret", capture.bodies[1]); second.Get("X-Hub-Signature-256") != want {
		t.Errorf("body signature = %q, want %q", second.Get("X-Hub-Signature-256"), want)
	}
}

func TestSubmitWebhookReusesConnectionsBetweenBursts(t *testing.T) {
	setWebhookDeliveryConfig(t, 1, nil)
	const burst = 20
	var opened atomic.Int32
	var arrived sync.WaitGroup
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		// Hold every request until the whole burst is in flight.
		arrived.Done()
		arrived.Wait()
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	for range 5 {
		arrived.Add(burst)
		var sent sync.WaitGroup
		for range burst {
			sent.Go(func() {
				if err := submitWebhook(t.Context(), map[string]any{"event": "message"}, srv.URL, nil); err != nil {
					t.Error(err)
				}
			})
		}
		sent.Wait()
	}
	// A connection returns to the pool just after its response, so a few may dial again.
	if got := opened.Load(); got > 2*burst {
		t.Fatalf("5 bursts of %d opened %d connections", burst, got)
	}
}

func TestSubmitWebhookDeviceHeadersReplaceGlobal(t *testing.T) {
	setWebhookDeliveryConfig(t, 1, map[string]string{"Authorization": "Bearer global"})
	srv, capture := startHeaderServer(t, http.StatusOK)

	device := &chatstorage.DeviceWebhookConfig{WebhookHeaders: map[string]string{"X-Tenant": "a"}}
	if err := submitWebhook(context.Background(), map[string]any{"event": "message"}, srv.URL, device); err != nil {
		t.Fatalf("submitWebhook: %v", err)
	}
	got := capture.headers[0]
	if got.Get("X-Tenant") != "a" || got.Get("Authorization") != "" {
		t.Fatalf("device URL must get only device headers, got %v", got)
	}
}

func TestSubmitWebhookHonoursMaxAttempts(t *testing.T) {
	setWebhookDeliveryConfig(t, 2, nil)
	srv, capture := startHeaderServer(t, http.StatusBadGateway, http.StatusServiceUnavailable)

	err := submitWebhook(t.Context(), map[string]any{"event": "message"}, srv.URL, nil)
	if err == nil || !strings.Contains(err.Error(), "status 503") {
		t.Fatalf("expected the last HTTP error after retries, got %v", err)
	}
	if len(capture.headers) != 2 {
		t.Fatalf("attempts = %d, want 2", len(capture.headers))
	}
}

func TestDeviceQRRetryStopsWhenLoginIsReplaced(t *testing.T) {
	setWebhookDeliveryConfig(t, 2, nil)
	slot := NewDeviceInstance("slot-qr", nil, nil)
	slot.SetClient(&whatsmeow.Client{})
	ctx := ContextWithDevice(t.Context(), slot.eventDevice(slot.GetClient()))
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		slot.SetClient(nil)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	if err := submitWebhook(ctx, map[string]any{"event": EventTypeDeviceQR}, srv.URL, nil); err == nil {
		t.Fatal("an undelivered code must not count as delivered")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1: the code belongs to a replaced login", got)
	}
}

func TestWebhookRetryEqualJitter(t *testing.T) {
	for retry, seconds := range []int{1, 2, 4, 8, 16, 32, 60, 60} {
		limit := time.Duration(seconds) * time.Second
		if got := webhookRetryLimit(retry); got != limit {
			t.Fatalf("retry %d limit = %v, want %v", retry, got, limit)
		}
		seen := make(map[time.Duration]bool)
		for range 10 {
			got := webhookRetryDelay(retry)
			if got < limit/2 || got >= limit {
				t.Fatalf("retry %d delay = %v, want [%v, %v)", retry, got, limit/2, limit)
			}
			seen[got] = true
		}
		if len(seen) == 1 {
			t.Fatalf("retry %d returned a constant delay", retry)
		}
	}
}

func TestWebhookDeliveryBudgetUsesMaximumWaits(t *testing.T) {
	oldTimeout := config.WhatsappWebhookTimeout
	t.Cleanup(func() { config.WhatsappWebhookTimeout = oldTimeout })
	config.WhatsappWebhookTimeout = 10 * time.Second
	for _, tc := range []struct{ attempts, seconds int }{
		{1, 10}, {5, 65}, {20, 20*10 + 63 + 13*60},
	} {
		setWebhookDeliveryConfig(t, tc.attempts, nil)
		if got := webhookDeliveryBudget(); got != time.Duration(tc.seconds)*time.Second {
			t.Fatalf("%d attempts: budget = %v, want %ds", tc.attempts, got, tc.seconds)
		}
	}
}

func TestSubmitWebhookKeepsTransportErrorPrivate(t *testing.T) {
	setWebhookDeliveryConfig(t, 1, nil)
	srv, _ := startHeaderServer(t, http.StatusOK)
	srv.Close()
	err := submitWebhook(t.Context(), nil, srv.URL+"/private-token", nil)
	if err == nil || strings.Contains(err.Error(), "private-token") || strings.Contains(err.Error(), "<nil>") {
		t.Fatalf("expected a transport failure without the private URL, got %v", err)
	}
	err = submitWebhook(t.Context(), nil, srv.URL+"/private-token/%zz", nil)
	if err == nil || strings.Contains(err.Error(), "private-token") {
		t.Fatal("invalid webhook URL should fail without disclosing the endpoint")
	}
}

func TestWebhookFailureLogsOmitEndpoints(t *testing.T) {
	setWebhookDeliveryConfig(t, 1, nil)
	fail, _ := startHeaderServer(t, http.StatusBadGateway)
	ok, _ := startHeaderServer(t, http.StatusOK)
	original := logrus.StandardLogger().Out
	t.Cleanup(func() { logrus.SetOutput(original) })
	var logs bytes.Buffer
	logrus.SetOutput(&logs)
	urls := []string{fail.URL + "/private-path?key=private-query", ok.URL}
	if err := forwardToWebhooks(t.Context(), nil, "message", urls, nil); err != nil {
		t.Fatalf("partial delivery: %v", err)
	}
	if err := forwardToWebhooks(t.Context(), nil, "message", urls[:1], nil); err == nil {
		t.Fatal("expected failure when all endpoints failed")
	}
	for _, private := range []string{"private-path", "private-query", fail.URL} {
		if strings.Contains(logs.String(), private) {
			t.Fatal("delivery failure log contains private endpoint data")
		}
	}
}

func TestGetWebhookURLsFromConfigSplitsList(t *testing.T) {
	raw := " https://a.example.com , ,https://b.example.com,https://a.example.com"
	got := getWebhookURLsFromConfig(&chatstorage.DeviceWebhookConfig{WebhookURL: &raw})
	if len(got) != 2 || got[0] != "https://a.example.com" || got[1] != "https://b.example.com" {
		t.Fatalf("urls = %v", got)
	}
	empty := " , "
	if webhookConfigFromRecord(&chatstorage.DeviceRecord{DeviceID: "d", WebhookURL: &empty}) != nil {
		t.Fatal("a device webhook without URLs must not replace the global webhook")
	}
}

func TestForwardToWebhooksDeliversInParallel(t *testing.T) {
	setWebhookDeliveryConfig(t, 1, nil)
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(slow.Close)
	fast, capture := startHeaderServer(t, http.StatusOK)

	done := make(chan error, 1)
	go func() {
		done <- forwardToWebhooks(context.Background(), map[string]any{"event": "message"}, "message", []string{slow.URL, fast.URL}, nil)
	}()
	deadline := time.After(5 * time.Second)
	for {
		capture.mu.Lock()
		n := len(capture.headers)
		capture.mu.Unlock()
		if n == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the fast URL waited for the slow one")
		case <-time.After(10 * time.Millisecond):
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("forwardToWebhooks: %v", err)
	}
}

type separatorOnlyWebhookRepo struct{ keepSlotStubStorage }

func (*separatorOnlyWebhookRepo) GetDeviceWebhookConfig(context.Context, string) (*chatstorage.DeviceWebhookConfig, error) {
	url := " , "
	return &chatstorage.DeviceWebhookConfig{WebhookURL: &url, WebhookHeaders: map[string]string{"Authorization": "Bearer device"}}, nil
}

// A device URL list of only separators must not count as a device webhook, or the
// device's headers would be sent to the global URLs.
func TestSlotWebhookConfigIgnoresSeparatorOnlyURLs(t *testing.T) {
	cfg, err := slotWebhookConfig(context.Background(), &separatorOnlyWebhookRepo{}, "org_2", false)
	if err != nil || cfg != nil {
		t.Fatalf("expected no device webhook, got %v, %v", cfg, err)
	}
}

func TestSlotWebhookRetryRejectsDeletedSlot(t *testing.T) {
	if _, err := slotWebhookConfig(t.Context(), deviceEventConfigRepo{}, "gone", true); err != errMissingWebhookDevice {
		t.Fatalf("missing slot should fail closed on retry: %v", err)
	}
}
