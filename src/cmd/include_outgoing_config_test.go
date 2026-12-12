package cmd

import (
	"os"
	"os/exec"
	"strconv"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/require"
)

func TestIncludeOutgoingConfigPrecedence(t *testing.T) {
	// Each process isolates Viper and the other globals changed by initEnvConfig.
	if os.Getenv("GOWA_OUTGOING_CONFIG_HELPER") == "1" {
		if value := os.Getenv("GOWA_OUTGOING_TEST_FLAG"); value != "" {
			require.NoError(t, rootCmd.ParseFlags([]string{"--webhook-include-outgoing=" + value}))
		}
		initEnvConfig()
		want, err := strconv.ParseBool(os.Getenv("GOWA_OUTGOING_TEST_WANT"))
		require.NoError(t, err)
		require.Equal(t, want, config.WhatsappWebhookIncludeOutgoing)
		return
	}

	for _, tc := range []struct {
		name, env, flag string
		want            bool
	}{
		{"default disabled", "", "", false},
		{"environment enabled", "true", "", true},
		{"explicit false overrides environment true", "true", "false", false},
		{"explicit true overrides environment false", "false", "true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binary, err := os.Executable()
			require.NoError(t, err)
			cmd := &exec.Cmd{Path: binary, Args: []string{binary, "-test.run=^TestIncludeOutgoingConfigPrecedence$"}}
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(),
				"GOWA_OUTGOING_CONFIG_HELPER=1",
				"WHATSAPP_WEBHOOK_INCLUDE_OUTGOING="+tc.env,
				"GOWA_OUTGOING_TEST_FLAG="+tc.flag,
				"GOWA_OUTGOING_TEST_WANT="+strconv.FormatBool(tc.want))
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}
