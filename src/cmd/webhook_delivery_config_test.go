package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/spf13/viper"
)

func TestLoadWebhookDeliveryConfig(t *testing.T) {
	oldAttempts, oldTimeout, oldHeaders, oldEntries := config.WhatsappWebhookMaxAttempts, config.WhatsappWebhookTimeout, config.WhatsappWebhookHeaders, webhookHeaderEntries
	t.Cleanup(func() {
		config.WhatsappWebhookMaxAttempts, config.WhatsappWebhookTimeout, config.WhatsappWebhookHeaders, webhookHeaderEntries = oldAttempts, oldTimeout, oldHeaders, oldEntries
		for _, key := range []string{"whatsapp_webhook_max_attempts", "whatsapp_webhook_timeout", "whatsapp_webhook_headers"} {
			viper.Set(key, "")
		}
	})

	viper.Set("whatsapp_webhook_max_attempts", "8")
	viper.Set("whatsapp_webhook_timeout", "20s")
	viper.Set("whatsapp_webhook_headers", "Authorization: Bearer abc,X-Tenant: 7")
	if err := loadWebhookDeliveryConfig(rootCmd); err != nil {
		t.Fatalf("load: %v", err)
	}
	if config.WhatsappWebhookMaxAttempts != 8 || config.WhatsappWebhookTimeout != 20*time.Second {
		t.Fatalf("got attempts=%d timeout=%s", config.WhatsappWebhookMaxAttempts, config.WhatsappWebhookTimeout)
	}
	if config.WhatsappWebhookHeaders["Authorization"] != "Bearer abc" || config.WhatsappWebhookHeaders["X-Tenant"] != "7" {
		t.Fatalf("headers = %v", config.WhatsappWebhookHeaders)
	}

	for _, tc := range []struct{ key, bad string }{
		{"whatsapp_webhook_max_attempts", "0"},
		{"whatsapp_webhook_timeout", "0s"},
		{"whatsapp_webhook_timeout", "3m"},
		{"whatsapp_webhook_headers", "Content-Type: text/plain"},
	} {
		key, bad := tc.key, tc.bad
		viper.Set(key, bad)
		err := loadWebhookDeliveryConfig(rootCmd)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "webhook") {
			t.Errorf("%s=%q: err = %v", key, bad, err)
		}
		viper.Set(key, map[string]string{
			"whatsapp_webhook_max_attempts": "5",
			"whatsapp_webhook_timeout":      "10s",
			"whatsapp_webhook_headers":      "",
		}[key])
		webhookHeaderEntries = nil
	}
}
