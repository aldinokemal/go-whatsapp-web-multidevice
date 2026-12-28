package whatsapp

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
)

type chatwootForwardQueueTestRepo struct {
	chatstorage.IChatStorageRepository
	events []*chatstorage.ChatwootForwardEvent
}

func (r *chatwootForwardQueueTestRepo) EnqueueChatwootForwardEvent(event *chatstorage.ChatwootForwardEvent) error {
	cloned := *event
	r.events = append(r.events, &cloned)
	return nil
}

func TestForwardPayloadToConfiguredWebhooks_NoWebhooksConfigured(t *testing.T) {
	ctx := context.Background()
	payload := map[string]any{"foo": "bar"}

	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = nil
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	originalSubmit := submitWebhookFn
	submitWebhookFn = func(context.Context, map[string]any, string, *chatstorage.DeviceWebhookConfig) error {
		t.Fatal("submitWebhookFn should not be invoked when no webhooks are configured")
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "test"); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

func TestForwardPayloadToConfiguredWebhooks_PartialFailure(t *testing.T) {
	ctx := context.Background()
	payload := map[string]any{"foo": "bar"}

	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = []string{"https://success", "https://fail", "https://success2"}
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	originalSubmit := submitWebhookFn
	var attempts []string
	var attemptsMu sync.Mutex // URLs are delivered in parallel
	submitWebhookFn = func(_ context.Context, _ map[string]any, url string, _ *chatstorage.DeviceWebhookConfig) error {
		attemptsMu.Lock()
		attempts = append(attempts, url)
		attemptsMu.Unlock()
		if strings.Contains(url, "fail") {
			return errors.New("boom")
		}
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "test"); err != nil {
		t.Fatalf("expected partial failure to return nil, got %v", err)
	}

	if len(attempts) != 3 {
		t.Fatalf("expected 3 attempts, got %d", len(attempts))
	}
}

func TestForwardPayloadToConfiguredWebhooks_AllFail(t *testing.T) {
	ctx := context.Background()
	payload := map[string]any{"foo": "bar"}

	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = []string{"https://fail1", "https://fail2"}
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	originalSubmit := submitWebhookFn
	submitWebhookFn = func(_ context.Context, _ map[string]any, url string, _ *chatstorage.DeviceWebhookConfig) error {
		return errors.New("failure for " + url)
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "test"); err == nil {
		t.Fatalf("expected error when all webhooks fail")
	}
}

// A webhook stuck in retry backoff must not hold back the Chatwoot forward (#962).
func TestForwardPayloadToConfiguredWebhooks_ChatwootNotBlockedByWebhook(t *testing.T) {
	origWebhooks, origEvents, origEnabled := config.WhatsappWebhook, config.WhatsappWebhookEvents, config.ChatwootEnabled
	origSubmit, origClient := submitWebhookFn, getChatwootClientFn
	t.Cleanup(func() {
		config.WhatsappWebhook, config.WhatsappWebhookEvents, config.ChatwootEnabled = origWebhooks, origEvents, origEnabled
		submitWebhookFn, getChatwootClientFn = origSubmit, origClient
	})
	config.WhatsappWebhook = []string{"https://down"}
	config.WhatsappWebhookEvents = nil
	config.ChatwootEnabled = true

	chatwootReached := make(chan struct{})
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) {
		close(chatwootReached)
		return nil, nil
	}
	submitWebhookFn = func(context.Context, map[string]any, string, *chatstorage.DeviceWebhookConfig) error {
		select {
		case <-chatwootReached:
			return nil
		case <-time.After(2 * time.Second):
			return errors.New("chatwoot forward did not start while the webhook was still being delivered")
		}
	}

	payload := map[string]any{"event": "message", "payload": map[string]any{"id": "MSG1"}}
	if err := forwardPayloadToConfiguredWebhooks(context.Background(), payload, "message"); err != nil {
		t.Fatal(err)
	}
}

func TestForwardPayloadToConfiguredWebhooks_EventWhitelist_FilteredOut(t *testing.T) {
	ctx := context.Background()
	payload := map[string]any{"foo": "bar"}

	originalWebhooks := config.WhatsappWebhook
	originalEvents := config.WhatsappWebhookEvents
	config.WhatsappWebhook = []string{"https://test.com"}
	config.WhatsappWebhookEvents = []string{"message"}
	defer func() {
		config.WhatsappWebhook = originalWebhooks
		config.WhatsappWebhookEvents = originalEvents
	}()

	called := false
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(context.Context, map[string]any, string, *chatstorage.DeviceWebhookConfig) error {
		called = true
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "message.ack"); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if called {
		t.Fatal("message.ack should be filtered by whitelist when only 'message' is allowed")
	}
}

func TestForwardPayloadToConfiguredWebhooks_EventWhitelist_Allowed(t *testing.T) {
	ctx := context.Background()
	payload := map[string]any{"foo": "bar"}

	originalWebhooks := config.WhatsappWebhook
	originalEvents := config.WhatsappWebhookEvents
	config.WhatsappWebhook = []string{"https://test.com"}
	config.WhatsappWebhookEvents = []string{"message", "message.ack"}
	defer func() {
		config.WhatsappWebhook = originalWebhooks
		config.WhatsappWebhookEvents = originalEvents
	}()

	called := false
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(context.Context, map[string]any, string, *chatstorage.DeviceWebhookConfig) error {
		called = true
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "message"); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !called {
		t.Fatal("message should be forwarded when in whitelist")
	}
}

func TestForwardPayloadToConfiguredWebhooks_EmptyWhitelist_AllowsAll(t *testing.T) {
	ctx := context.Background()
	payload := map[string]any{"foo": "bar"}

	originalWebhooks := config.WhatsappWebhook
	originalEvents := config.WhatsappWebhookEvents
	config.WhatsappWebhook = []string{"https://test.com"}
	config.WhatsappWebhookEvents = []string{}
	defer func() {
		config.WhatsappWebhook = originalWebhooks
		config.WhatsappWebhookEvents = originalEvents
	}()

	called := false
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(context.Context, map[string]any, string, *chatstorage.DeviceWebhookConfig) error {
		called = true
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "any.event"); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !called {
		t.Fatal("any event should be forwarded when whitelist is empty")
	}
}

func TestForwardPayloadToConfiguredWebhooks_WhitelistCaseInsensitive(t *testing.T) {
	ctx := context.Background()
	payload := map[string]any{"foo": "bar"}

	originalWebhooks := config.WhatsappWebhook
	originalEvents := config.WhatsappWebhookEvents
	config.WhatsappWebhook = []string{"https://test.com"}
	config.WhatsappWebhookEvents = []string{"MESSAGE", "Message.Ack"}
	defer func() {
		config.WhatsappWebhook = originalWebhooks
		config.WhatsappWebhookEvents = originalEvents
	}()

	called := 0
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(context.Context, map[string]any, string, *chatstorage.DeviceWebhookConfig) error {
		called++
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "message"); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "message.ack"); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if called != 2 {
		t.Fatalf("expected 2 calls (case-insensitive match), got %d", called)
	}
}

func TestEnqueueChatwootForwardRetryStoresTransientMessageFailure(t *testing.T) {
	repo := &chatwootForwardQueueTestRepo{}
	payload := map[string]any{
		"payload": map[string]any{
			"id":      "wa-queue-1",
			"chat_id": "628123456789@s.whatsapp.net",
		},
	}

	queued := enqueueChatwootForwardRetry(repo, "device-a@s.whatsapp.net", "message", payload, &chatwoot.HTTPStatusError{
		StatusCode: http.StatusInternalServerError,
		Op:         "create message",
		Body:       "unavailable",
	})
	if !queued {
		t.Fatal("expected transient Chatwoot failure to be queued")
	}
	if len(repo.events) != 1 {
		t.Fatalf("queued events = %d, want 1", len(repo.events))
	}
	event := repo.events[0]
	if event.DeviceID != "device-a@s.whatsapp.net" || event.EventName != "message" || event.WhatsAppMessageID != "wa-queue-1" {
		t.Fatalf("unexpected queued event: %+v", event)
	}
	if !strings.Contains(event.PayloadJSON, "wa-queue-1") || event.NextAttemptAt.IsZero() {
		t.Fatalf("queued event missing payload/next attempt: %+v", event)
	}
}

func TestEnqueueChatwootForwardRetrySkipsPermanentFailure(t *testing.T) {
	repo := &chatwootForwardQueueTestRepo{}
	payload := map[string]any{
		"payload": map[string]any{"id": "wa-permanent"},
	}

	queued := enqueueChatwootForwardRetry(repo, "device-a@s.whatsapp.net", "message", payload, &chatwoot.HTTPStatusError{
		StatusCode: http.StatusBadRequest,
		Op:         "create message",
		Body:       "bad payload",
	})
	if queued {
		t.Fatal("permanent Chatwoot failure should not be queued")
	}
	if len(repo.events) != 0 {
		t.Fatalf("queued events = %d, want 0", len(repo.events))
	}
}

func TestEnqueueChatwootForwardRetryLeavesOutRawMessage(t *testing.T) {
	repo := &chatwootForwardQueueTestRepo{}
	data := map[string]any{
		"id":   "wa-raw-1",
		"body": "hi",
		"raw":  map[string]any{"message": map[string]any{"imageMessage": map[string]any{"mediaKey": "AQID"}}},
	}

	queued := enqueueChatwootForwardRetry(repo, "device-a@s.whatsapp.net", "message", map[string]any{"payload": data}, &chatwoot.HTTPStatusError{
		StatusCode: http.StatusInternalServerError,
		Op:         "create message",
	})
	if !queued || len(repo.events) != 1 {
		t.Fatalf("queued = %v with %d events, want one queued event", queued, len(repo.events))
	}
	if got := repo.events[0].PayloadJSON; strings.Contains(got, "mediaKey") || !strings.Contains(got, `"body":"hi"`) {
		t.Fatalf("queued payload = %s, want the parsed fields without raw", got)
	}
	if _, ok := data["raw"]; !ok {
		t.Fatal("the live payload must keep raw for the webhook legs")
	}
}

// retryWorkerTestRepo records which terminal action the retry worker takes for a
// due event so a test can distinguish "rescheduled" from "marked done/deleted".
type retryWorkerTestRepo struct {
	chatstorage.IChatStorageRepository
	due       []*chatstorage.ChatwootForwardEvent
	failedIDs []int64
	doneIDs   []int64
}

func (r *retryWorkerTestRepo) ListDueChatwootForwardEvents(_ time.Time, _ int) ([]*chatstorage.ChatwootForwardEvent, error) {
	return r.due, nil
}

func (r *retryWorkerTestRepo) MarkChatwootForwardEventFailed(id int64, _ string, _ time.Time) error {
	r.failedIDs = append(r.failedIDs, id)
	return nil
}

func (r *retryWorkerTestRepo) MarkChatwootForwardEventDone(id int64) error {
	r.doneIDs = append(r.doneIDs, id)
	return nil
}

func TestCancelledChatwootRetryWorkerLeavesQueueUntouched(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	repo := &retryWorkerTestRepo{due: []*chatstorage.ChatwootForwardEvent{{ID: 7}}}
	RunChatwootForwardRetryWorker(ctx, repo)
	if len(repo.doneIDs)+len(repo.failedIDs) != 0 {
		t.Fatal("retry worker started another job after cancellation")
	}
}

func TestProcessDueChatwootForwardRetriesReschedulesOnRegistryUnavailable(t *testing.T) {
	// Reproduces the P1 data-loss bug: when the registry is uninitialized, a due
	// retry must be rescheduled, NOT marked done (which deletes it without ever
	// delivering the message).
	orig := getChatwootClientFn
	t.Cleanup(func() { getChatwootClientFn = orig })
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) {
		return nil, chatwoot.ErrClientRegistryUnavailable
	}

	repo := &retryWorkerTestRepo{
		due: []*chatstorage.ChatwootForwardEvent{
			{ID: 7, DeviceID: "dev", EventName: "message", WhatsAppMessageID: "wa-1", PayloadJSON: `{"payload":{"id":"wa-1"}}`},
		},
	}

	processDueChatwootForwardRetries(t.Context(), repo)

	if len(repo.doneIDs) != 0 {
		t.Fatalf("retry job must not be marked done on nil registry, got done=%v", repo.doneIDs)
	}
	if len(repo.failedIDs) != 1 || repo.failedIDs[0] != 7 {
		t.Fatalf("retry job should be rescheduled, got failed=%v", repo.failedIDs)
	}
}

func TestEnqueueChatwootForwardRetrySkipsRegistryUnavailable(t *testing.T) {
	// An uninitialized registry is a wiring/startup condition, not a transient
	// network failure. The live path must NOT enqueue a retry that would only
	// fail the same way (and, in MCP-only deployments, accumulate forever).
	repo := &chatwootForwardQueueTestRepo{}
	payload := map[string]any{
		"payload": map[string]any{"id": "wa-no-registry"},
	}

	queued := enqueueChatwootForwardRetry(repo, "device-a@s.whatsapp.net", "message", payload, chatwoot.ErrClientRegistryUnavailable)
	if queued {
		t.Fatal("registry-unavailable failure should not be queued")
	}
	if len(repo.events) != 0 {
		t.Fatalf("queued events = %d, want 0", len(repo.events))
	}
}

func TestExtractStructuredMessageContentWithContactPayload(t *testing.T) {
	payload := map[string]any{
		"contact": webhookContactPayload{
			DisplayName: "Alice",
			PhoneNumber: "+62 812 3456 7890",
		},
	}

	got := extractStructuredMessageContent(payload)
	want := "Contact: Alice (+62 812 3456 7890)"
	if got != want {
		t.Fatalf("extractStructuredMessageContent() = %q, want %q", got, want)
	}
}

func TestExtractStructuredMessageContentWithContactsArrayPayload(t *testing.T) {
	payload := map[string]any{
		"contacts_array": []webhookContactPayload{
			{
				DisplayName: "Alice",
				PhoneNumber: "+62 812 3456 7890",
			},
			{
				DisplayName: "Bob",
				PhoneNumber: "+62 813 9876 5432",
			},
		},
	}

	got := extractStructuredMessageContent(payload)
	want := "Contacts: Alice (+62 812 3456 7890)"
	if got != want {
		t.Fatalf("extractStructuredMessageContent() = %q, want %q", got, want)
	}
}

func TestGetWebhookConfigForDevice_NoDeviceID(t *testing.T) {
	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = []string{"https://global-webhook.com"}
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	config, err := (webhookDeviceIdentity{payloadID: ""}).webhookConfig(t.Context(), false)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if config != nil {
		t.Fatalf("expected nil config for empty deviceID, got %v", config)
	}
}

func TestGetWebhookConfigForDevice_DeviceNotFound(t *testing.T) {
	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = []string{"https://global-webhook.com"}
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	originalStorageForTest := webhookStorageForTest
	webhookStorageForTest = func(deviceJID string) (*chatstorage.DeviceRecord, error) {
		return nil, nil // not found, no error
	}
	defer func() { webhookStorageForTest = originalStorageForTest }()

	config, err := (webhookDeviceIdentity{payloadID: "unknown-device-jid@s.whatsapp.net"}).webhookConfig(t.Context(), false)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if config != nil {
		t.Fatalf("expected nil config when device not found, got %v", config)
	}
}

func TestGetWebhookConfigForDevice_FallbackToGlobal(t *testing.T) {
	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = []string{"https://global-webhook.com"}
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	originalStorageForTest := webhookStorageForTest
	emptyURL := ""
	webhookStorageForTest = func(deviceJID string) (*chatstorage.DeviceRecord, error) {
		return &chatstorage.DeviceRecord{
			DeviceID:   deviceJID,
			WebhookURL: &emptyURL,
		}, nil
	}
	defer func() { webhookStorageForTest = originalStorageForTest }()

	config, err := (webhookDeviceIdentity{payloadID: "6289600000000@s.whatsapp.net"}).webhookConfig(t.Context(), false)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if config != nil {
		t.Fatalf("expected nil config when device has no webhook, got %v", config)
	}
}

func TestGetWebhookConfigForDevice_DeviceSpecificOverride(t *testing.T) {
	deviceWebhookURL := "https://device-specific-webhook.com"
	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = []string{"https://global-webhook.com"}
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	originalStorageForTest := webhookStorageForTest
	webhookStorageForTest = func(deviceJID string) (*chatstorage.DeviceRecord, error) {
		return &chatstorage.DeviceRecord{
			DeviceID:   deviceJID,
			WebhookURL: &deviceWebhookURL,
		}, nil
	}
	defer func() { webhookStorageForTest = originalStorageForTest }()

	config, err := (webhookDeviceIdentity{payloadID: "6289600000000@s.whatsapp.net"}).webhookConfig(t.Context(), false)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if config == nil {
		t.Fatal("expected non-nil config when device has webhook")
	}
	if config.WebhookURL == nil || *config.WebhookURL != deviceWebhookURL {
		t.Fatalf("expected device-specific webhook %s, got %v", deviceWebhookURL, config.WebhookURL)
	}
}

func TestForwardPayloadToConfiguredWebhooks_WithDeviceSpecificWebhook(t *testing.T) {
	ctx := context.Background()
	deviceWebhookURL := "https://device-specific-webhook.com"
	payload := map[string]any{
		"foo":        "bar",
		"device_jid": "6289600000000@s.whatsapp.net",
	}

	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = []string{"https://global-webhook.com"}
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	originalStorageForTest := webhookStorageForTest
	webhookStorageForTest = func(deviceJID string) (*chatstorage.DeviceRecord, error) {
		return &chatstorage.DeviceRecord{
			DeviceID:   deviceJID,
			WebhookURL: &deviceWebhookURL,
		}, nil
	}
	defer func() { webhookStorageForTest = originalStorageForTest }()

	var calledURLs []string
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(_ context.Context, _ map[string]any, url string, _ *chatstorage.DeviceWebhookConfig) error {
		calledURLs = append(calledURLs, url)
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "test"); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if len(calledURLs) != 1 {
		t.Fatalf("expected 1 webhook call (device-specific override), got %d", len(calledURLs))
	}
	if calledURLs[0] != deviceWebhookURL {
		t.Fatalf("expected device-specific webhook %s, got %s", deviceWebhookURL, calledURLs[0])
	}
}

func TestForwardPayloadToConfiguredWebhooks_DeviceWebhookCleared_FallsBackToGlobal(t *testing.T) {
	ctx := context.Background()
	payload := map[string]any{
		"foo":        "bar",
		"device_jid": "6289600000000@s.whatsapp.net",
	}

	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = []string{"https://global-webhook.com"}
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	originalStorageForTest := webhookStorageForTest
	emptyURL := ""
	webhookStorageForTest = func(deviceJID string) (*chatstorage.DeviceRecord, error) {
		return &chatstorage.DeviceRecord{
			DeviceID:   deviceJID,
			WebhookURL: &emptyURL,
		}, nil
	}
	defer func() { webhookStorageForTest = originalStorageForTest }()

	var calledURLs []string
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(_ context.Context, _ map[string]any, url string, _ *chatstorage.DeviceWebhookConfig) error {
		calledURLs = append(calledURLs, url)
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "test"); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if len(calledURLs) != 1 {
		t.Fatalf("expected 1 webhook call (global fallback), got %d", len(calledURLs))
	}
	if calledURLs[0] != "https://global-webhook.com" {
		t.Fatalf("expected global webhook, got %s", calledURLs[0])
	}
}

func TestWebhookPolicyLookupRetry(t *testing.T) {
	const deviceURL, globalURL = "https://device.test/hook", "https://global.test/hook"
	readErr := errors.New("device policy unavailable")
	for _, tc := range []struct {
		name      string
		stillDown bool
		merge     bool
		wantURLs  []string
	}{
		{name: "unavailable", stillDown: true},
		{name: "unavailable with merge", stillDown: true, merge: true},
		{name: "recovered device override", wantURLs: []string{deviceURL}},
		{name: "recovered with merge", merge: true, wantURLs: []string{deviceURL, globalURL}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				origURLs, origMerge, origChatwoot := config.WhatsappWebhook, config.WhatsappWebhookDeviceMergeGlobal, config.ChatwootEnabled
				origLookup, origSubmit, origClient := webhookStorageForTest, submitWebhookFn, getChatwootClientFn
				defer func() {
					config.WhatsappWebhook, config.WhatsappWebhookDeviceMergeGlobal, config.ChatwootEnabled = origURLs, origMerge, origChatwoot
					webhookStorageForTest, submitWebhookFn, getChatwootClientFn = origLookup, origSubmit, origClient
				}()
				config.WhatsappWebhook, config.WhatsappWebhookDeviceMergeGlobal, config.ChatwootEnabled = []string{globalURL}, tc.merge, true
				attempts, chatwootCalls := 0, 0
				getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) {
					chatwootCalls++
					return nil, nil
				}
				webhookStorageForTest = func(string) (*chatstorage.DeviceRecord, error) {
					attempts++
					if attempts == 1 || tc.stillDown {
						return nil, readErr
					}
					url := deviceURL
					return &chatstorage.DeviceRecord{WebhookURL: &url}, nil
				}
				delivered := make(chan string, 4)
				submitWebhookFn = func(_ context.Context, _ map[string]any, url string, _ *chatstorage.DeviceWebhookConfig) error {
					if attempts < 2 || tc.stillDown {
						t.Errorf("webhook submission before policy resolved: %s", url)
					}
					delivered <- url
					return nil
				}

				err := forwardPayloadToConfiguredWebhooks(context.Background(), map[string]any{"device_jid": "device-a"}, "message")
				synctest.Wait()
				if (tc.stillDown && !errors.Is(err, readErr)) || (!tc.stillDown && err != nil) {
					t.Errorf("unexpected forward error: %v", err)
				}
				if attempts != 2 || chatwootCalls != 1 {
					t.Errorf("got %d policy reads and %d Chatwoot calls", attempts, chatwootCalls)
				}
				close(delivered)
				var urls []string
				for url := range delivered {
					urls = append(urls, url)
				}
				slices.Sort(urls)
				if !slices.Equal(urls, tc.wantURLs) {
					t.Errorf("delivered to %v, want %v", urls, tc.wantURLs)
				}
			})
		})
	}
}

func TestWebhookPolicyRetryKeepsEmittingCompanion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		deliveries := captureDeviceWebhooks(t)
		slot := companionInstance("auto-slot", "12345", 2)
		// The webhook is stored under a named row found by its AD JID, not by the auto-slot ID.
		slot.SetChatStorage(deviceEventConfigRepo{})
		ad, bare := slot.ADJID(), slot.JID()
		url := "https://device.test/hook"
		reads := 0
		webhookStorageForTest = func(key string) (*chatstorage.DeviceRecord, error) {
			if key != ad {
				t.Fatalf("lookup used %q, want original companion %q", key, ad)
			}
			reads++
			if reads == 1 {
				slot.ResetClient()
				return nil, errors.New("device policy unavailable")
			}
			return &chatstorage.DeviceRecord{DeviceID: "named-slot", WebhookURL: &url}, nil
		}

		err := forwardPayloadToConfiguredWebhooks(ContextWithDevice(context.Background(), slot), map[string]any{"device_jid": bare}, "message")
		if err != nil {
			t.Fatal(err)
		}
		if delivered := recvWebhook(t, deliveries); delivered.url != url || reads != 2 {
			t.Errorf("got %s after %d lookups, want original device after retry", delivered.url, reads)
		}
	})
}

func TestWebhookPolicyRetryRequiresOriginalDeviceRecord(t *testing.T) {
	const globalURL = "https://global.example.test/webhook"
	for _, tc := range []struct {
		name       string
		bareRecord *chatstorage.DeviceRecord
		wantGlobal bool
	}{
		{name: "logout removed both JIDs"},
		{name: "bare JID now belongs to a sibling", bareRecord: &chatstorage.DeviceRecord{DeviceID: "sibling"}},
		{name: "original legacy slot has no override", bareRecord: &chatstorage.DeviceRecord{DeviceID: "original"}, wantGlobal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				deliveries := captureDeviceWebhooks(t)
				slot := companionInstance("original", "12345", 2)
				ad, bare := slot.ADJID(), slot.JID()
				var reads []string
				webhookStorageForTest = func(key string) (*chatstorage.DeviceRecord, error) {
					reads = append(reads, key)
					if len(reads) == 1 {
						slot.ResetClient()
						return nil, errors.New("device policy unavailable")
					}
					if key == bare {
						return tc.bareRecord, nil
					}
					return nil, nil
				}
				err := forwardPayloadToConfiguredWebhooks(ContextWithDevice(context.Background(), slot), map[string]any{"device_jid": bare}, "message")
				if !slices.Equal(reads, []string{ad, ad, bare}) {
					t.Fatalf("unexpected policy reads: %v", reads)
				}
				if tc.wantGlobal {
					if err != nil {
						t.Fatal(err)
					}
					if delivery := recvWebhook(t, deliveries); delivery.url != globalURL {
						t.Errorf("delivered to %q, want global webhook", delivery.url)
					}
				} else if err == nil || len(deliveries) != 0 {
					t.Errorf("unresolved device: err=%v, deliveries=%d", err, len(deliveries))
				}
			})
		})
	}
}

// TestForwardPayloadToConfiguredWebhooks_DeviceWebhookOnly_NoGlobal verifies that when
// no global webhook is configured but a device-specific webhook is set, events are
// forwarded to the device-specific webhook. This is the primary path aldinokemal asked
// to verify: "the feature should work when only a device webhook is set."
func TestForwardPayloadToConfiguredWebhooks_DeviceWebhookOnly_NoGlobal(t *testing.T) {
	ctx := context.Background()
	deviceWebhookURL := "https://device-only-webhook.example.com"
	payload := map[string]any{
		"foo":        "bar",
		"device_jid": "6289600000000@s.whatsapp.net",
	}

	// Ensure no global webhook is configured
	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = nil
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	originalStorageForTest := webhookStorageForTest
	webhookStorageForTest = func(deviceJID string) (*chatstorage.DeviceRecord, error) {
		return &chatstorage.DeviceRecord{
			DeviceID:   deviceJID,
			WebhookURL: &deviceWebhookURL,
		}, nil
	}
	defer func() { webhookStorageForTest = originalStorageForTest }()

	var calledURLs []string
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(_ context.Context, _ map[string]any, url string, _ *chatstorage.DeviceWebhookConfig) error {
		calledURLs = append(calledURLs, url)
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "message"); err != nil {
		t.Fatalf("expected no error when only device webhook is set, got %v", err)
	}

	if len(calledURLs) != 1 {
		t.Fatalf("expected 1 webhook call (device-specific only), got %d calls: %v", len(calledURLs), calledURLs)
	}
	if calledURLs[0] != deviceWebhookURL {
		t.Fatalf("expected device-specific webhook %s, got %s", deviceWebhookURL, calledURLs[0])
	}
}

// TestAddWebhookDeviceID pins the issue #578 enrichment: webhook payloads carry
// the device_id REST uses, resolved from device_jid, so multi-tenant consumers can
// map an event back to the device they registered.
func TestAddWebhookDeviceID(t *testing.T) {
	orig := deviceIDForJIDFn
	defer func() { deviceIDForJIDFn = orig }()

	t.Run("injects device_id resolved from device_jid", func(t *testing.T) {
		deviceIDForJIDFn = func(jid string) string {
			if jid == "556283088170@s.whatsapp.net" {
				return "org_2"
			}
			return ""
		}
		payload := map[string]any{"device_jid": "556283088170@s.whatsapp.net"}
		addWebhookDeviceID(payload)
		if payload["device_id"] != "org_2" {
			t.Fatalf("expected device_id=org_2, got %v", payload["device_id"])
		}
		// device_jid keeps the account JID.
		if payload["device_jid"] != "556283088170@s.whatsapp.net" {
			t.Fatalf("device_jid must be unchanged, got %v", payload["device_jid"])
		}
	})

	t.Run("no device_id when JID is unmapped", func(t *testing.T) {
		deviceIDForJIDFn = func(string) string { return "" }
		payload := map[string]any{"device_jid": "unknown@s.whatsapp.net"}
		addWebhookDeviceID(payload)
		if _, ok := payload["device_id"]; ok {
			t.Fatalf("expected no device_id for unmapped JID, got %v", payload["device_id"])
		}
	})

	t.Run("does not overwrite an existing device_id", func(t *testing.T) {
		deviceIDForJIDFn = func(string) string { return "resolved" }
		payload := map[string]any{"device_jid": "x@s.whatsapp.net", "device_id": "preset"}
		addWebhookDeviceID(payload)
		if payload["device_id"] != "preset" {
			t.Fatalf("expected existing device_id to be preserved, got %v", payload["device_id"])
		}
	})
}

// TestDeviceIDForJIDEmpty pins the empty-JID guard: it must short-circuit to ""
// before touching the device manager, regardless of global manager state.
func TestDeviceIDForJIDEmpty(t *testing.T) {
	if got := deviceIDForJID(""); got != "" {
		t.Fatalf("expected empty device id for empty jid, got %q", got)
	}
}

// TestForwardPayloadInjectsDeviceID verifies the device id is enriched in the
// real forward path before reaching the webhook submitter.
func TestForwardPayloadInjectsDeviceID(t *testing.T) {
	ctx := context.Background()

	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = []string{"https://test.com"}
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	origResolve := deviceIDForJIDFn
	deviceIDForJIDFn = func(jid string) string {
		if jid == "556283088170@s.whatsapp.net" {
			return "org_2"
		}
		return ""
	}
	defer func() { deviceIDForJIDFn = origResolve }()

	var captured map[string]any
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *chatstorage.DeviceWebhookConfig) error {
		captured = payload
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	payload := map[string]any{"event": "message", "device_jid": "556283088170@s.whatsapp.net"}
	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "message"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if captured == nil {
		t.Fatal("expected submitWebhookFn to be invoked")
	}
	if captured["device_id"] != "org_2" {
		t.Fatalf("expected forwarded payload device_id=org_2, got %v", captured["device_id"])
	}
}

// Sibling slots share the bare number, so the JID lookup alone could name either;
// the emitting slot from the context must win.
func TestForwardPayloadDeviceIDPrefersEmittingSlot(t *testing.T) {
	got := captureDeviceWebhooks(t)
	deviceIDForJIDFn = func(string) string { return "sales" }

	bare := "6281200000001@s.whatsapp.net"
	support := &DeviceInstance{id: "support", jid: bare, adJID: "6281200000001:13@s.whatsapp.net"}
	ctx := ContextWithDevice(context.Background(), support)
	payload := map[string]any{"event": EventTypeMessage, "device_jid": bare, "payload": map[string]any{}}
	if err := forwardPayloadToConfiguredWebhooks(ctx, payload, EventTypeMessage); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	delivered := recvWebhook(t, got)
	if delivered.body["device_id"] != "support" || delivered.body["device_jid"] != bare {
		t.Fatalf("expected device_id=support and device_jid=%s, got %v / %v", bare, delivered.body["device_id"], delivered.body["device_jid"])
	}
}
