package cmd

import (
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
)

func TestReceiptConfigPrecedence(t *testing.T) {
	boolFlagPrecedence{
		testName: "TestReceiptConfigPrecedence",
		flagName: "webhook-all-device-receipts",
		envName:  "WHATSAPP_WEBHOOK_ALL_DEVICE_RECEIPTS",
		target:   &config.WhatsappWebhookAllDeviceReceipts,
	}.run(t, []boolFlagPrecedenceCase{
		{"default disabled", "", "", false},
		{"environment enabled", "true", "", true},
		{"environment disabled", "false", "", false},
		{"explicit false overrides environment true", "true", "false", false},
		{"explicit true overrides environment false", "false", "true", true},
	})
}
