package cmd

import (
	"os"
	"os/exec"
	"strconv"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/require"
)

// boolFlagPrecedenceCase is one environment/CLI combination and the value
// initEnvConfig must settle on. An empty env or flag leaves it unset.
type boolFlagPrecedenceCase struct {
	name, env, flag string
	want            bool
}

// fullBoolFlagPrecedenceCases covers defaults, env alone, CLI alone and an
// explicit CLI value overriding the environment.
var fullBoolFlagPrecedenceCases = []boolFlagPrecedenceCase{
	{"default disabled", "", "", false},
	{"environment enabled", "true", "", true},
	{"environment disabled", "false", "", false},
	{"CLI enabled without environment", "", "true", true},
	{"CLI disabled without environment", "", "false", false},
	{"explicit false overrides environment true", "true", "false", false},
	{"explicit true overrides environment false", "false", "true", true},
}

// boolFlagSetting is a boolean setting initEnvConfig resolves from its CLI
// flag, its environment variable and its default.
type boolFlagSetting struct {
	envName string
	target  *bool
}

// boolFlagSettings lists the settings covered, keyed by flag name.
var boolFlagSettings = map[string]boolFlagSetting{
	"chatwoot-message-status":     {"CHATWOOT_MESSAGE_STATUS", &config.ChatwootMessageStatus},
	"chatwoot-revoke-on-delete":   {"CHATWOOT_REVOKE_ON_DELETE", &config.ChatwootRevokeOnDelete},
	"webhook-all-device-receipts": {"WHATSAPP_WEBHOOK_ALL_DEVICE_RECEIPTS", &config.WhatsappWebhookAllDeviceReceipts},
}

const boolFlagHelperEnv = "GOWA_BOOL_FLAG_HELPER"

// runBoolFlagPrecedence checks that flagName follows flag > env > default.
// Each case runs TestBoolFlagPrecedenceChild in a child process, since
// initEnvConfig changes Viper and other package globals.
func runBoolFlagPrecedence(t *testing.T, flagName string, cases []boolFlagPrecedenceCase) {
	t.Helper()
	setting, ok := boolFlagSettings[flagName]
	require.True(t, ok, "add %s to boolFlagSettings", flagName)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestBoolFlagPrecedenceChild$")
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(),
				boolFlagHelperEnv+"="+flagName,
				setting.envName+"="+tc.env,
				"GOWA_BOOL_FLAG_VALUE="+tc.flag,
				"GOWA_BOOL_FLAG_WANT="+strconv.FormatBool(tc.want))
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}

// TestBoolFlagPrecedenceChild is the child side of runBoolFlagPrecedence. It
// applies one case and checks the resolved value; outside a child it skips.
func TestBoolFlagPrecedenceChild(t *testing.T) {
	flagName := os.Getenv(boolFlagHelperEnv)
	if flagName == "" {
		t.Skip("runs only as a runBoolFlagPrecedence child process")
	}
	setting, ok := boolFlagSettings[flagName]
	require.True(t, ok, "unknown flag %s", flagName)
	original := *setting.target
	flag := rootCmd.PersistentFlags().Lookup(flagName)
	originalChanged := flag.Changed
	t.Cleanup(func() {
		*setting.target = original
		flag.Changed = originalChanged
	})
	if value := os.Getenv("GOWA_BOOL_FLAG_VALUE"); value != "" {
		require.NoError(t, rootCmd.ParseFlags([]string{"--" + flagName + "=" + value}))
	}
	initEnvConfig()
	want, err := strconv.ParseBool(os.Getenv("GOWA_BOOL_FLAG_WANT"))
	require.NoError(t, err)
	require.Equal(t, want, *setting.target)
}
