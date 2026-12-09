package cmd

import (
	"os"
	"os/exec"
	"strconv"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/require"
)

func TestChatwootMessageStatusConfigPrecedence(t *testing.T) {
	if os.Getenv("GOWA_STATUS_CONFIG_HELPER") == "1" {
		original := config.ChatwootMessageStatus
		flag := rootCmd.PersistentFlags().Lookup("chatwoot-message-status")
		originalChanged := flag.Changed
		t.Cleanup(func() {
			config.ChatwootMessageStatus = original
			flag.Changed = originalChanged
		})
		if value := os.Getenv("GOWA_STATUS_TEST_FLAG"); value != "" {
			require.NoError(t, rootCmd.ParseFlags([]string{"--chatwoot-message-status=" + value}))
		}
		initEnvConfig()
		want, err := strconv.ParseBool(os.Getenv("GOWA_STATUS_TEST_WANT"))
		require.NoError(t, err)
		require.Equal(t, want, config.ChatwootMessageStatus)
		return
	}

	for _, tc := range []struct {
		name, env, flag string
		want            bool
	}{
		{"default disabled", "", "", false},
		{"environment enabled", "true", "", true},
		{"environment disabled", "false", "", false},
		{"CLI enabled without environment", "", "true", true},
		{"CLI disabled without environment", "", "false", false},
		{"explicit false overrides environment true", "true", "false", false},
		{"explicit true overrides environment false", "false", "true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestChatwootMessageStatusConfigPrecedence$")
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(),
				"GOWA_STATUS_CONFIG_HELPER=1",
				"CHATWOOT_MESSAGE_STATUS="+tc.env,
				"GOWA_STATUS_TEST_FLAG="+tc.flag,
				"GOWA_STATUS_TEST_WANT="+strconv.FormatBool(tc.want))
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}
