package whatsapp

import (
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
)

func TestRedactProxyURLMasksUserinfo(t *testing.T) {
	for raw, want := range map[string]string{
		"ftp://ACCESS_TOKEN@proxy.internal:1080": "ftp://***@proxy.internal:1080",
		"socks5://user:pass@proxy.internal:1080": "socks5://***@proxy.internal:1080",
		"http://proxy.internal:8080":             "http://proxy.internal:8080",
		"socks5://[::1]:1080":                    "socks5://[::1]:1080",
		"socks5://user:pass@proxy.internal:1080/DUMMY_TOKEN?k=DUMMY_TOKEN#DUMMY_TOKEN": "socks5://***@proxy.internal:1080",
		"http://proxy.internal:8080/?token=DUMMY_TOKEN":                                "http://proxy.internal:8080",
	} {
		if got := redactProxyURL(raw); got != want {
			t.Fatalf("redactProxyURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

// applyProxy logs the route it installs or refuses; neither line may carry a token.
func TestApplyProxyLogsNoToken(t *testing.T) {
	for _, proxyURL := range []string{
		"socks5://DUMMY_TOKEN:DUMMY_TOKEN@relay.internal:1080",
		// Stored before paths and queries were rejected; it is now refused and logged.
		"socks5://relay.internal:1080/?token=DUMMY_TOKEN#DUMMY_TOKEN",
	} {
		logger := &captureLogger{}
		applyProxy(whatsmeow.NewClient(newTestSQLStore(t).NewDevice(), nil), "slot-a", proxyURL, logger)
		if len(logger.lines) != 1 || strings.Contains(logger.lines[0], "DUMMY_TOKEN") {
			t.Fatalf("applyProxy(%q) logged %q", proxyURL, logger.lines)
		}
	}
}
