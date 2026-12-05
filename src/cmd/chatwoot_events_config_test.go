package cmd

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/require"
)

func TestChatwootEventsConfigPrecedence(t *testing.T) {
	if os.Getenv("GOWA_CHATWOOT_EVENTS_HELPER") == "1" {
		if value := os.Getenv("GOWA_CHATWOOT_EVENTS_FLAG"); value != "" {
			require.NoError(t, rootCmd.ParseFlags([]string{"--chatwoot-events=" + value}))
		}
		initEnvConfig()
		require.Equal(t, os.Getenv("CHATWOOT_FORWARD_REST_SENDS") == "true", config.ChatwootForwardRESTSends)
		require.Equal(t, os.Getenv("GOWA_CHATWOOT_EVENTS_WANT"), strings.Join(config.ChatwootEvents, ","))
		return
	}

	for _, tc := range []struct{ name, env, flag, want, restSends string }{
		{"unset", "", "", "", ""},
		{"environment", "message, message.ack", "", "message,message.ack", "true"},
		{"CLI without environment", "", "message", "message", ""},
		{"CLI overrides environment", "device.logged_out", "message", "message", "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestChatwootEventsConfigPrecedence$")
			cmd.Dir = t.TempDir()
			env := slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "CHATWOOT_FORWARD_REST_SENDS=") })
			if tc.restSends != "" {
				env = append(env, "CHATWOOT_FORWARD_REST_SENDS="+tc.restSends)
			}
			cmd.Env = append(env,
				"GOWA_CHATWOOT_EVENTS_HELPER=1",
				"CHATWOOT_EVENTS="+tc.env,
				"GOWA_CHATWOOT_EVENTS_FLAG="+tc.flag,
				"GOWA_CHATWOOT_EVENTS_WANT="+tc.want)
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}
