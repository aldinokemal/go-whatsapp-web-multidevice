package cmd

import "testing"

func TestReceiptConfigPrecedence(t *testing.T) {
	runBoolFlagPrecedence(t, "webhook-all-device-receipts", []boolFlagPrecedenceCase{
		{"default disabled", "", "", false},
		{"environment enabled", "true", "", true},
		{"environment disabled", "false", "", false},
		{"explicit false overrides environment true", "true", "false", false},
		{"explicit true overrides environment false", "false", "true", true},
	})
}
