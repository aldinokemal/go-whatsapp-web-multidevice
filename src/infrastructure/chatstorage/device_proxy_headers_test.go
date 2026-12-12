package chatstorage

import (
	"context"
	"testing"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

func TestSQLiteRepositoryStoresDeviceWebhookHeadersAndProxy(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	if err := repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "session-a", JID: "628123456789@s.whatsapp.net"}); err != nil {
		t.Fatalf("save device record: %v", err)
	}

	urls := "https://a.example.com/hook,https://b.example.com/hook"
	headers := map[string]string{"Authorization": "Bearer tenant-a"}
	if _, err := repo.PatchDeviceWebhookConfig(t.Context(), "session-a", domainChatStorage.DeviceWebhookPatch{WebhookURL: &urls, WebhookHeaders: headers}); err != nil {
		t.Fatalf("set webhook config: %v", err)
	}
	cfg, err := repo.GetDeviceWebhookConfig(context.Background(), "session-a")
	if err != nil || cfg == nil {
		t.Fatalf("get webhook config: %v %v", cfg, err)
	}
	if cfg.WebhookHeaders["Authorization"] != "Bearer tenant-a" || *cfg.WebhookURL != urls {
		t.Fatalf("webhook config = %+v", cfg)
	}
	record, err := repo.GetDeviceRecordByJID("628123456789@s.whatsapp.net")
	if err != nil || record == nil || record.WebhookHeaders["Authorization"] != "Bearer tenant-a" {
		t.Fatalf("record headers = %+v, %v", record, err)
	}

	// Clearing the headers stores none.
	if _, err := repo.PatchDeviceWebhookConfig(t.Context(), "session-a", domainChatStorage.DeviceWebhookPatch{WebhookHeaders: map[string]string{}}); err != nil {
		t.Fatalf("clear headers: %v", err)
	}
	if cfg, _ = repo.GetDeviceWebhookConfig(context.Background(), "session-a"); cfg.WebhookHeaders != nil {
		t.Fatalf("headers after clear = %v", cfg.WebhookHeaders)
	}

	if got, err := repo.GetDeviceProxyURL("session-a"); err != nil || got != "" {
		t.Fatalf("default proxy = %q, %v", got, err)
	}
	if err := repo.SetDeviceProxyURL("session-a", "socks5://u:p@proxy:1080"); err != nil {
		t.Fatalf("set proxy: %v", err)
	}
	if got, _ := repo.GetDeviceProxyURL("session-a"); got != "socks5://u:p@proxy:1080" {
		t.Fatalf("proxy = %q", got)
	}
	if err := repo.SetDeviceProxyURL("missing", "socks5://proxy:1080"); err == nil {
		t.Fatal("expected an error for an unknown device")
	}
	if got, err := repo.GetDeviceProxyURL("missing"); err != nil || got != "" {
		t.Fatalf("unknown device proxy = %q, %v", got, err)
	}
}
