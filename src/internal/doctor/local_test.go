package doctor

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestLocalBind(t *testing.T) {
	for _, host := range []string{"", "localhost", "127.0.0.1", "[::1]", "internal.example"} {
		require.True(t, validBind(host, "3000"))
	}
	for _, host := range []string{"::1", "localhost:8080", "http://localhost", "bad host", "[invalid]"} {
		require.False(t, validBind(host, "3000"))
	}
	for _, port := range []string{"", "0", "65536", "abc"} {
		require.False(t, validBind("localhost", port))
	}
}

func TestLocalWarnings(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	checks := CheckLocal(Settings{Host: "localhost", Port: "3000", AuthAllowed: true, AuthComplete: true, SamplePassword: true, WebhookEnabled: true, WebhookValid: true, UnstableKey: true, MediaValid: true})
	statuses := map[string]string{}
	for _, c := range checks {
		statuses[c.Code] = c.Status
	}
	for _, code := range []string{"SAMPLE_PASSWORD", "STATICS_PUBLIC", "WEBHOOK_KEY_UNSTABLE", "TOOL_MISSING"} {
		require.Equal(t, "warn", statuses[code])
	}
	require.Equal(t, "skip", statuses["REMOTE_UNVERIFIED"])
	require.Equal(t, "skip", statuses["CONVERSION_UNVERIFIED"])
}
