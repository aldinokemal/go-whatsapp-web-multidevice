package rest

import (
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
)

func TestPerDeviceWebhookURLOmitsCredentials(t *testing.T) {
	originalWebhookURL := config.ChatwootWebhookURL
	originalBasePath := config.AppBasePath
	defer func() {
		config.ChatwootWebhookURL = originalWebhookURL
		config.AppBasePath = originalBasePath
	}()

	config.AppBasePath = "/api"
	for base, want := range map[string]string{
		"https://user:pass@gowa.example/chatwoot/webhook?secret=the-web-secret#fragment": "https://gowa.example/chatwoot/webhook/dev",
		"https://gowa.example/%zz?secret=the-web-secret":                                 "/api/chatwoot/webhook/dev",
		"": "/api/chatwoot/webhook/dev",
	} {
		config.ChatwootWebhookURL = base
		if got := perDeviceWebhookURL("dev"); got != want {
			t.Errorf("perDeviceWebhookURL() = %q, want %q", got, want)
		}
	}
}
