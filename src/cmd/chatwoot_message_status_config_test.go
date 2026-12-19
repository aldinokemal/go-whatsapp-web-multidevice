package cmd

import "testing"

func TestChatwootMessageStatusConfigPrecedence(t *testing.T) {
	runBoolFlagPrecedence(t, "chatwoot-message-status", fullBoolFlagPrecedenceCases)
}
