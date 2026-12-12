package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestEnvironmentFlagPrecedence(t *testing.T) {
	// Isolate the command flags, Viper file and global settings.
	if os.Getenv("GOWA_ENV_CONFIG_HELPER") == "1" {
		require.NoError(t, rootCmd.ParseFlags([]string{
			"--port=4444", "--debug=false", "--ui-update-interval=2h", "--basic-auth=user:cli:pass",
			"--db-keys-uri=", "--webhook-events=message", "--auto-download-media=false",
			"--chatwoot-days-limit-import-messages=7", "--chatwoot-enabled=true",
		}))
		initEnvConfig()
		require.Equal(t, "4444", config.AppPort)
		require.False(t, config.AppDebug)
		require.Equal(t, 2*time.Hour, config.AppUIUpdateInterval)
		require.Equal(t, []string{"user:cli:pass"}, config.AppBasicAuthCredential)
		require.Empty(t, config.DBKeysURI)
		require.Equal(t, []string{"message"}, config.WhatsappWebhookEvents)
		require.False(t, config.WhatsappAutoDownloadMedia)
		require.Equal(t, 7, config.ChatwootDaysLimitImportMessages)
		require.True(t, config.ChatwootEnabled)
		require.Equal(t, "env-host", config.AppHost)
		require.Equal(t, 30*time.Second, config.WhatsappPresencePulseDuration)
		require.Equal(t, 5*time.Minute, config.ChatwootWebhookSignatureTolerance)
		require.Equal(t, "Bearer test-only", config.WhatsappWebhookHeaders["Authorization"])
		return
	}

	binary, err := os.Executable()
	require.NoError(t, err)
	cmd := &exec.Cmd{Path: binary, Args: []string{binary, "-test.run=^TestEnvironmentFlagPrecedence$"}}
	cmd.Dir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(cmd.Dir, ".env"), []byte(
		"APP_HOST=file-host\nAPP_DEBUG=true\nWHATSAPP_WEBHOOK_HEADERS=Authorization: Bearer test-only\n"), 0600))
	cmd.Env = []string{"GOWA_ENV_CONFIG_HELPER=1", "APP_HOST=env-host", "APP_PORT=9999",
		"APP_UI_UPDATE_INTERVAL=3600", "APP_BASIC_AUTH=user:env", "DB_KEYS_URI=file:keys.db",
		"WHATSAPP_WEBHOOK_EVENTS=message.ack", "WHATSAPP_AUTO_DOWNLOAD_MEDIA=true",
		"CHATWOOT_DAYS_LIMIT_IMPORT_MESSAGES=3", "CHATWOOT_ENABLED=false", "WHATSAPP_PRESENCE_PULSE_DURATION=30s",
		"CHATWOOT_WEBHOOK_SIGNATURE_TOLERANCE=5m"}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.NotContains(t, string(out), "test-only")
}

func TestRejectInvalidDurations(t *testing.T) {
	viper.AutomaticEnv()
	settings := map[string]*time.Duration{
		"APP_UI_UPDATE_INTERVAL":               &config.AppUIUpdateInterval,
		"WHATSAPP_PRESENCE_PULSE_INTERVAL":     &config.WhatsappPresencePulseInterval,
		"WHATSAPP_PRESENCE_PULSE_DURATION":     &config.WhatsappPresencePulseDuration,
		"CHATWOOT_WEBHOOK_SIGNATURE_TOLERANCE": &config.ChatwootWebhookSignatureTolerance,
	}
	for key, target := range settings {
		original := *target
		t.Cleanup(func() { *target = original })
		t.Setenv(key, "1m")
	}
	for key := range settings {
		t.Run(key, func(t *testing.T) {
			for _, raw := range []string{"300", "0", "-1s"} {
				t.Setenv(key, raw)
				require.ErrorContains(t, loadPositiveDurations(rootCmd), key)
			}
		})
	}
}

func TestHelpSkipsAppStartup(t *testing.T) {
	dir := t.TempDir()
	out, stderr, rc := runVersionHelper(t, dir, []string{"APP_UI_UPDATE_INTERVAL=invalid"}, "help", "rest")
	require.Zero(t, rc, stderr)
	require.Contains(t, out, "--ui-update-interval")
	require.Empty(t, dirEntries(t, dir))
}
