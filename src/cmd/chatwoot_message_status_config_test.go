package cmd

import (
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
)

func TestChatwootMessageStatusConfigPrecedence(t *testing.T) {
	boolFlagPrecedence{
		testName: "TestChatwootMessageStatusConfigPrecedence",
		flagName: "chatwoot-message-status",
		envName:  "CHATWOOT_MESSAGE_STATUS",
		target:   &config.ChatwootMessageStatus,
	}.run(t, fullBoolFlagPrecedenceCases)
}
