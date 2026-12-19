package cmd

import "testing"

func TestChatwootRevokeOnDeleteConfigPrecedence(t *testing.T) {
	runBoolFlagPrecedence(t, "chatwoot-revoke-on-delete", fullBoolFlagPrecedenceCases)
}
