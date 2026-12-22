package doctor

import (
	"testing"

	"github.com/stretchr/testify/require"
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
	var missing []string
	statuses := map[string]string{}
	for _, c := range checks {
		statuses[c.Code] = c.Status
		if c.Code == "TOOL_MISSING" {
			require.Equal(t, "warn", c.Status)
			missing = append(missing, c.ID)
		}
	}
	require.ElementsMatch(t, []string{"ffmpeg", "cwebp", "dwebp", "webpmux"}, missing)
	for _, code := range []string{"SAMPLE_PASSWORD", "STATICS_PUBLIC", "WEBHOOK_KEY_UNSTABLE"} {
		require.Equal(t, "warn", statuses[code])
	}
	require.Equal(t, "skip", statuses["REMOTE_UNVERIFIED"])
	require.Equal(t, "skip", statuses["CONVERSION_UNVERIFIED"])
}
