package chatstorage

import (
	"database/sql"
	"errors"
	"testing"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

func TestSQLiteRepositoryStoresAndClearsDeviceProxy(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	if err := repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a"}); err != nil {
		t.Fatalf("save device record: %v", err)
	}

	got, err := repo.GetDeviceProxyURL("slot-a")
	if err != nil || got != nil {
		t.Fatalf("new device proxy = %v, %v; want nil, nil", got, err)
	}

	proxyURL := "socks5://slot-a:secret@relay.internal:1080"
	if err := repo.SetDeviceProxyURL("slot-a", &proxyURL); err != nil {
		t.Fatalf("set device proxy: %v", err)
	}
	got, err = repo.GetDeviceProxyURL("slot-a")
	if err != nil || got == nil || *got != proxyURL {
		t.Fatalf("device proxy = %v, %v; want %q", got, err, proxyURL)
	}

	// Re-saving the record (as login and boot reconciliation do) keeps the proxy.
	if err := repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a", JID: "628123456789@s.whatsapp.net"}); err != nil {
		t.Fatalf("re-save device record: %v", err)
	}
	got, err = repo.GetDeviceProxyURL("slot-a")
	if err != nil || got == nil || *got != proxyURL {
		t.Fatalf("device proxy after re-save = %v, %v; want %q", got, err, proxyURL)
	}

	if err := repo.SetDeviceProxyURL("slot-a", nil); err != nil {
		t.Fatalf("clear device proxy: %v", err)
	}
	got, err = repo.GetDeviceProxyURL("slot-a")
	if err != nil || got != nil {
		t.Fatalf("cleared device proxy = %v, %v; want nil, nil", got, err)
	}
}

func TestSQLiteRepositorySetDeviceProxyRequiresRegisteredDevice(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	proxyURL := "socks5://relay.internal:1080"
	if err := repo.SetDeviceProxyURL("missing", &proxyURL); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("set proxy on missing device = %v, want sql.ErrNoRows", err)
	}
	if got, err := repo.GetDeviceProxyURL("missing"); err != nil || got != nil {
		t.Fatalf("proxy of missing device = %v, %v; want nil, nil", got, err)
	}
}
