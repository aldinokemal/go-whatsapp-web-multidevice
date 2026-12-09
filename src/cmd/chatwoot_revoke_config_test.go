package cmd

import (
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
)

func TestChatwootRevokeOnDeleteConfigPrecedence(t *testing.T) {
	boolFlagPrecedence{
		testName: "TestChatwootRevokeOnDeleteConfigPrecedence",
		flagName: "chatwoot-revoke-on-delete",
		envName:  "CHATWOOT_REVOKE_ON_DELETE",
		target:   &config.ChatwootRevokeOnDelete,
	}.run(t, fullBoolFlagPrecedenceCases)
}
