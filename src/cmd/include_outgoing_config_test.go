package cmd

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/require"
)

func TestBoolSettingPrecedence(t *testing.T) {
	settings := []struct {
		flag, env string
		target    *bool
	}{
		{"webhook-include-outgoing", "WHATSAPP_WEBHOOK_INCLUDE_OUTGOING", &config.WhatsappWebhookIncludeOutgoing},
		{"webhook-include-raw", "WHATSAPP_WEBHOOK_INCLUDE_RAW", &config.WhatsappWebhookIncludeRaw},
		{"send-exact-number", "WHATSAPP_SEND_EXACT_NUMBER", &config.WhatsappSendExactNumber},
	}
	// Each process isolates Viper and the other globals changed by initEnvConfig.
	if os.Getenv("GOWA_OUTGOING_CONFIG_HELPER") == "1" {
		i, err := strconv.Atoi(os.Getenv("GOWA_OUTGOING_TEST_SETTING"))
		require.NoError(t, err)
		setting := settings[i]
		if value := os.Getenv("GOWA_OUTGOING_TEST_FLAG"); value != "" {
			require.NoError(t, rootCmd.ParseFlags([]string{"--" + setting.flag + "=" + value}))
		}
		initEnvConfig()
		want, err := strconv.ParseBool(os.Getenv("GOWA_OUTGOING_TEST_WANT"))
		require.NoError(t, err)
		require.Equal(t, want, *setting.target)
		return
	}

	// The child keeps the first of duplicate entries, so drop inherited values.
	inherited := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		for _, setting := range settings {
			if strings.HasPrefix(entry, setting.env+"=") {
				return true
			}
		}
		return false
	})
	for i, setting := range settings {
		for _, tc := range []struct {
			name, env, flag string
			want            bool
		}{
			{"default disabled", "", "", false},
			{"environment enabled", "true", "", true},
			{"explicit false overrides environment true", "true", "false", false},
			{"explicit true overrides environment false", "false", "true", true},
		} {
			t.Run(setting.flag+" "+tc.name, func(t *testing.T) {
				env := append(slices.Clone(inherited),
					"GOWA_OUTGOING_CONFIG_HELPER=1",
					"GOWA_OUTGOING_TEST_SETTING="+strconv.Itoa(i),
					setting.env+"="+tc.env,
					"GOWA_OUTGOING_TEST_FLAG="+tc.flag,
					"GOWA_OUTGOING_TEST_WANT="+strconv.FormatBool(tc.want))
				runConfigTest(t, t.TempDir(), env)
			})
		}
	}
}

// A typo must not start the server with the protection off.
func TestSendExactNumberRejectsMalformedValue(t *testing.T) {
	_, stderr, rc := runVersionHelper(t, t.TempDir(), []string{"WHATSAPP_SEND_EXACT_NUMBER=yes please"}, "rest")
	require.NotZero(t, rc)
	require.Contains(t, stderr, "WHATSAPP_SEND_EXACT_NUMBER must be true or false")
}
