package cmd

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/store/sqlstore"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/mediastore"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	uimcp "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	_ "github.com/lib/pq"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// REST and MCP share the same usecases and device manager.
type services struct {
	uimcp.Deps
	Blast           send.IBlastUsecase
	Call            domainCall.ICallUsecase
	Device          domainDevice.IDeviceUsecase
	dm              *whatsapp.DeviceManager
	repo            domainChatStorage.IChatStorageRepository
	db              *sql.DB
	sendWorkersDone <-chan struct{}
	waitSends       func()
}

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Short: "Send free whatsapp API",
	Long: `This application is from clone https://github.com/aldinokemal/go-whatsapp-web-multidevice, 
you can send whatsapp over http api but your whatsapp account have to be multi device version`,
}

func init() {
	time.Local = time.UTC

	rootCmd.CompletionOptions.DisableDefaultCmd = true

	initFlags()
}

// loadFullHistoryConfig applies the full-history settings from the environment
// unless the matching flag was passed, and rejects a limit below 1 instead of
// falling back to the default.
func loadFullHistoryConfig(cmd *cobra.Command) error {
	flags := cmd.PersistentFlags()
	if !flags.Changed("full-history-sync") && viper.IsSet("whatsapp_full_history_sync") {
		config.WhatsappFullHistorySync = viper.GetBool("whatsapp_full_history_sync")
	}
	if raw := viper.GetString("whatsapp_full_history_days"); raw != "" && !flags.Changed("full-history-days") {
		days, err := positiveUint32Setting("WHATSAPP_FULL_HISTORY_DAYS", raw)
		if err != nil {
			return err
		}
		config.WhatsappFullHistoryDays = days
	}
	if raw := viper.GetString("whatsapp_full_history_size_mb"); raw != "" {
		size, err := positiveUint32Setting("WHATSAPP_FULL_HISTORY_SIZE_MB", raw)
		if err != nil {
			return err
		}
		config.WhatsappFullHistorySizeMB = size
	}
	if config.WhatsappFullHistoryDays == 0 {
		return fmt.Errorf("--full-history-days must be at least 1")
	}
	return nil
}

// loadTimezoneConfig applies APP_TIMEZONE unless --timezone was passed and
// resolves it, rejecting an unknown zone instead of falling back to UTC.
func loadTimezoneConfig(cmd *cobra.Command) error {
	if raw := viper.GetString("app_timezone"); raw != "" && !cmd.PersistentFlags().Changed("timezone") {
		config.AppTimezone = raw
	}
	name := strings.TrimSpace(config.AppTimezone)
	location, err := time.LoadLocation(name)
	// "" and "Local" would silently resolve to UTC (init pins time.Local to UTC).
	// Unset stays "UTC", the default, so only an explicitly blank value is rejected.
	if err != nil || name == "" || name == "Local" {
		return fmt.Errorf("invalid timezone %q (APP_TIMEZONE or --timezone): use an IANA name such as Europe/Paris", config.AppTimezone)
	}
	config.AppLocation = location
	return nil
}

// Viper.GetDuration treats a bare number as nanoseconds. Require the same
// duration syntax as a CLI flag, and skip the environment for explicit flags.
func loadDuration(cmd *cobra.Command, env, flag string, target *time.Duration) error {
	if cmd.PersistentFlags().Changed(flag) {
		return nil
	}
	if raw := viper.GetString(env); raw != "" {
		d, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("%s must be a duration such as 2s or 1m, got %q", strings.ToUpper(env), raw)
		}
		*target = d
	}
	return nil
}

func loadPositiveDurations(cmd *cobra.Command) error {
	for _, setting := range []struct {
		env, flag string
		target    *time.Duration
	}{
		{"app_ui_update_interval", "ui-update-interval", &config.AppUIUpdateInterval},
		{"whatsapp_presence_pulse_interval", "presence-pulse-interval", &config.WhatsappPresencePulseInterval},
		{"whatsapp_presence_pulse_duration", "presence-pulse-duration", &config.WhatsappPresencePulseDuration},
		{"chatwoot_webhook_signature_tolerance", "chatwoot-webhook-signature-tolerance", &config.ChatwootWebhookSignatureTolerance},
	} {
		if err := loadDuration(cmd, setting.env, setting.flag, setting.target); err != nil {
			return err
		}
		if *setting.target <= 0 {
			return fmt.Errorf("%s or --%s must be positive", strings.ToUpper(setting.env), setting.flag)
		}
	}
	return nil
}

// loadWebhookDeliveryConfig applies the webhook retry, timeout and header
// settings from the environment unless the matching flag was passed, then
// validates the result.
func loadWebhookDeliveryConfig(cmd *cobra.Command) error {
	flags := cmd.PersistentFlags()
	if raw := viper.GetString("whatsapp_webhook_max_attempts"); raw != "" && !flags.Changed("webhook-max-attempts") {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("WHATSAPP_WEBHOOK_MAX_ATTEMPTS must be a whole number, got %q", raw)
		}
		config.WhatsappWebhookMaxAttempts = n
	}
	if err := loadDuration(cmd, "whatsapp_webhook_timeout", "webhook-timeout", &config.WhatsappWebhookTimeout); err != nil {
		return err
	}
	if config.WhatsappWebhookMaxAttempts < 1 || config.WhatsappWebhookMaxAttempts > 20 {
		return fmt.Errorf("webhook max attempts must be between 1 and 20, got %d", config.WhatsappWebhookMaxAttempts)
	}
	// Bounded so one event cannot hold a delivery for hours: at most 20 attempts
	// of 2m each plus capped waits.
	if config.WhatsappWebhookTimeout <= 0 || config.WhatsappWebhookTimeout > 2*time.Minute {
		return fmt.Errorf("webhook timeout must be greater than zero and at most 2m, got %s", config.WhatsappWebhookTimeout)
	}

	if raw := viper.GetString("whatsapp_webhook_headers"); raw != "" && !flags.Changed("webhook-headers") {
		webhookHeaderEntries = strings.Split(raw, ",")
	}
	headers, err := validations.ParseWebhookHeaders(webhookHeaderEntries)
	if err != nil {
		return fmt.Errorf("WHATSAPP_WEBHOOK_HEADERS or --webhook-headers: %w", err)
	}
	config.WhatsappWebhookHeaders = headers
	return nil
}

// webhookHeaderEntries holds the raw "Name: value" entries before parsing.
var webhookHeaderEntries []string

// sendPacingDaily and sendPacingNewChats hold the raw limit lists before parsing.
var sendPacingDaily, sendPacingNewChats string

// loadSendPacingConfig applies the send pacing settings from the environment
// unless the matching flag was passed. A malformed limit stops startup instead
// of silently running without the limits the operator asked for.
func loadSendPacingConfig(cmd *cobra.Command) error {
	flags := cmd.PersistentFlags()
	if raw := viper.GetString("whatsapp_send_pacing_enabled"); raw != "" && !flags.Changed("send-pacing-enabled") {
		enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("WHATSAPP_SEND_PACING_ENABLED must be true or false")
		}
		config.SendPacingEnabled = enabled
	}
	if raw := viper.GetString("whatsapp_send_pacing_per_minute"); raw != "" && !flags.Changed("send-pacing-per-minute") {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("WHATSAPP_SEND_PACING_PER_MINUTE must be a whole number, got %q", raw)
		}
		config.SendPacingPerMinute = n
	}
	if config.SendPacingPerMinute < 0 {
		return fmt.Errorf("WHATSAPP_SEND_PACING_PER_MINUTE or --send-pacing-per-minute must be at least 0")
	}
	for _, list := range []struct {
		env, flag string
		raw       string
		target    *[]int
		optional  bool // a single 0 turns the cap off
	}{
		{"whatsapp_send_pacing_daily_limits", "send-pacing-daily-limits", sendPacingDaily, &config.SendPacingDailyLimits, false},
		{"whatsapp_send_pacing_new_chat_limits", "send-pacing-new-chat-limits", sendPacingNewChats, &config.SendPacingNewChatLimits, true},
	} {
		raw := list.raw
		if env := viper.GetString(list.env); env != "" && !flags.Changed(list.flag) {
			raw = env
		}
		*list.target = nil
		if raw = strings.TrimSpace(raw); raw == "" || (list.optional && raw == "0") {
			continue
		}
		limits, err := config.ParseSendPacingLimits(raw)
		if err != nil {
			return fmt.Errorf("%s or --%s: %w", strings.ToUpper(list.env), list.flag, err)
		}
		*list.target = limits
	}
	if config.SendPacingEnabled && len(config.SendPacingDailyLimits) == 0 {
		return fmt.Errorf("send pacing needs WHATSAPP_SEND_PACING_DAILY_LIMITS or --send-pacing-daily-limits")
	}
	return nil
}

// positiveUint32Setting parses a whole-number setting of at least 1.
func positiveUint32Setting(name, raw string) (uint32, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 32)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("%s must be a whole number of at least 1, got %q", name, raw)
	}
	return uint32(n), nil
}

func loadDeviceName(cmd *cobra.Command, name string) {
	if cmd.PersistentFlags().Changed("os") {
		name = config.AppOs
	}
	if strings.TrimSpace(name) == "" {
		config.AppOs = "GOWA"
		config.DeviceName = config.AppOs + " " + config.AppVersion
		return
	}
	config.AppOs = name
	config.DeviceName = name
}

func loadMediaStorage() error {
	remote, err := configuredMediaStore()
	if err == nil {
		mediastore.Remote = remote
	}
	return err
}

func configuredMediaStore() (*mediastore.S3, error) {
	switch strings.ToLower(strings.TrimSpace(config.MediaStorage)) {
	case "local":
		return nil, nil
	case "s3":
		var pathStyle bool
		var err error
		if raw := viper.GetString("s3_force_path_style"); raw != "" {
			pathStyle, err = strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return nil, fmt.Errorf("S3_FORCE_PATH_STYLE must be true or false")
			}
		}
		return mediastore.NewS3(mediastore.S3Config{
			Bucket:          viper.GetString("s3_bucket"),
			Region:          viper.GetString("s3_region"),
			Endpoint:        viper.GetString("s3_endpoint"),
			Prefix:          viper.GetString("s3_prefix"),
			AccessKeyID:     viper.GetString("s3_access_key_id"),
			SecretAccessKey: viper.GetString("s3_secret_access_key"),
			SessionToken:    viper.GetString("s3_session_token"),
			ForcePathStyle:  pathStyle,
		})
	default:
		return nil, fmt.Errorf("MEDIA_STORAGE or --media-storage must be local or s3")
	}
}

// initEnvConfig applies env and .env values only when Cobra did not set the flag.
func initEnvConfig() {
	utils.LoadConfig(".")
	fmt.Println(utils.RedactSettings(viper.AllSettings()))
	if err := applyEnvSettings(); err != nil {
		logrus.Fatal(err)
	}
	if err := loadMediaStorage(); err != nil {
		logrus.Fatal(err)
	}
}

func applyEnvSettings() error {
	flags := rootCmd.PersistentFlags()
	envString := func(flag, key string, target *string) {
		if raw := viper.GetString(key); raw != "" && !flags.Changed(flag) {
			*target = raw
		}
	}
	envBool := func(flag, key string, target *bool) {
		if !flags.Changed(flag) && viper.GetString(key) != "" {
			*target = viper.GetBool(key)
		}
	}
	// Retain whitespace in credentials and empty entries in event allowlists.
	envList := func(flag, key string, target *[]string) {
		if raw := viper.GetString(key); raw != "" && !flags.Changed(flag) {
			*target = strings.Split(raw, ",")
		}
	}
	envTrimmedList := func(flag, key string, target *[]string) {
		if raw := viper.GetString(key); raw != "" && !flags.Changed(flag) {
			*target = splitComma(raw)
		}
	}

	loadDeviceName(rootCmd, viper.GetString("app_os"))
	if err := loadFullHistoryConfig(rootCmd); err != nil {
		return err
	}
	if err := loadTimezoneConfig(rootCmd); err != nil {
		return err
	}
	if err := loadPositiveDurations(rootCmd); err != nil {
		return err
	}
	if err := loadWebhookDeliveryConfig(rootCmd); err != nil {
		return err
	}
	if err := loadSendPacingConfig(rootCmd); err != nil {
		return err
	}

	envString("port", "app_port", &config.AppPort)
	envString("host", "app_host", &config.AppHost)
	envBool("debug", "app_debug", &config.AppDebug)
	envList("basic-auth", "app_basic_auth", &config.AppBasicAuthCredential)
	if raw := viper.GetString("app_statics_require_auth"); raw != "" && !flags.Changed("statics-require-auth") {
		// A typo must not silently leave files public.
		enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("APP_STATICS_REQUIRE_AUTH must be true or false")
		}
		config.AppStaticsRequireAuth = enabled
	}
	envString("base-path", "app_base_path", &config.AppBasePath)
	envList("trusted-proxies", "app_trusted_proxies", &config.AppTrustedProxies)
	envList("cors-allowed-origins", "app_cors_allowed_origins", &config.AppCORSAllowedOrigins)

	envBool("ui-enabled", "app_ui_enabled", &config.AppUIEnabled)
	envBool("ui-auto-update", "app_ui_auto_update", &config.AppUIAutoUpdate)
	envString("ui-repo", "app_ui_repo", &config.AppUIRepo)
	envString("ui-asset-name", "app_ui_asset_name", &config.AppUIAssetName)
	envString("ui-asset-sha256", "app_ui_asset_sha256", &config.AppUIAssetSHA256)
	envBool("mcp-enabled", "mcp_enabled", &config.McpEnabled)

	envString("db-uri", "db_uri", &config.DBURI)
	envString("db-keys-uri", "db_keys_uri", &config.DBKeysURI)
	envString("chat-storage-uri", "chat_storage_uri", &config.ChatStorageURI)
	envString("media-storage", "media_storage", &config.MediaStorage)

	envString("autoreply", "whatsapp_auto_reply", &config.WhatsappAutoReplyMessage)
	envBool("auto-mark-read", "whatsapp_auto_mark_read", &config.WhatsappAutoMarkRead)
	envBool("auto-download-media", "whatsapp_auto_download_media", &config.WhatsappAutoDownloadMedia)
	envBool("ignore-status-media", "whatsapp_ignore_status_media", &config.WhatsappIgnoreStatusMedia)
	if raw := viper.GetString("whatsapp_send_exact_number"); raw != "" && !flags.Changed("send-exact-number") {
		// A typo must not silently allow sends to another spelling.
		enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("WHATSAPP_SEND_EXACT_NUMBER must be true or false")
		}
		config.WhatsappSendExactNumber = enabled
	}
	envList("webhook", "whatsapp_webhook", &config.WhatsappWebhook)
	envString("webhook-secret", "whatsapp_webhook_secret", &config.WhatsappWebhookSecret)
	envBool("webhook-insecure-skip-verify", "whatsapp_webhook_insecure_skip_verify", &config.WhatsappWebhookInsecureSkipVerify)
	envList("webhook-events", "whatsapp_webhook_events", &config.WhatsappWebhookEvents)
	envTrimmedList("webhook-ignore-jids", "whatsapp_webhook_ignore_jids", &config.WhatsappWebhookIgnoreJids)
	envBool("webhook-include-outgoing", "whatsapp_webhook_include_outgoing", &config.WhatsappWebhookIncludeOutgoing)
	envBool("webhook-include-raw", "whatsapp_webhook_include_raw", &config.WhatsappWebhookIncludeRaw)
	envBool("webhook-all-device-receipts", "whatsapp_webhook_all_device_receipts", &config.WhatsappWebhookAllDeviceReceipts)
	envBool("webhook-device-merge-global", "whatsapp_webhook_device_merge_global", &config.WhatsappWebhookDeviceMergeGlobal)
	envBool("auto-reject-call", "whatsapp_auto_reject_call", &config.WhatsappAutoRejectCall)
	envBool("voip-enabled", "whatsapp_voip_enabled", &config.WhatsappVoIPEnabled)
	envString("voip-plugin-path", "whatsapp_voip_plugin_path", &config.WhatsappVoIPPluginPath)
	envString("presence-on-connect", "whatsapp_presence_on_connect", &config.WhatsappPresenceOnConnect)
	envString("whatsapp-proxy", "whatsapp_proxy", &config.WhatsappProxy)
	envBool("presence-pulse-enabled", "whatsapp_presence_pulse_enabled", &config.WhatsappPresencePulseEnabled)

	envBool("chatwoot-enabled", "chatwoot_enabled", &config.ChatwootEnabled)
	envString("chatwoot-device-id", "chatwoot_device_id", &config.ChatwootDeviceID)
	envBool("chatwoot-import-messages", "chatwoot_import_messages", &config.ChatwootImportMessages)
	if !flags.Changed("chatwoot-days-limit-import-messages") && viper.IsSet("chatwoot_days_limit_import_messages") {
		config.ChatwootDaysLimitImportMessages = viper.GetInt("chatwoot_days_limit_import_messages")
	}
	envString("chatwoot-import-db-uri", "chatwoot_import_db_uri", &config.ChatwootImportDBURI)
	envBool("chatwoot-import-placeholder-media-message", "chatwoot_import_placeholder_media_message", &config.ChatwootImportPlaceholderMediaMessage)
	envBool("chatwoot-import-media-with-rest", "chatwoot_import_media_with_rest", &config.ChatwootImportMediaWithREST)
	envBool("chatwoot-auto-create", "chatwoot_auto_create", &config.ChatwootAutoCreate)
	envString("chatwoot-inbox-name", "chatwoot_inbox_name", &config.ChatwootInboxName)
	envString("chatwoot-webhook-url", "chatwoot_webhook_url", &config.ChatwootWebhookURL)
	envString("chatwoot-webhook-secret", "chatwoot_webhook_secret", &config.ChatwootWebhookSecret)
	envTrimmedList("chatwoot-allowed-hosts", "chatwoot_allowed_hosts", &config.ChatwootAllowedHosts)
	envBool("chatwoot-reopen-conversation", "chatwoot_reopen_conversation", &config.ChatwootReopenConversation)
	envBool("chatwoot-conversation-pending", "chatwoot_conversation_pending", &config.ChatwootConversationPending)
	envTrimmedList("chatwoot-ignore-jids", "chatwoot_ignore_jids", &config.ChatwootIgnoreJids)
	envBool("chatwoot-sign-msg", "chatwoot_sign_msg", &config.ChatwootSignMsg)
	envString("chatwoot-sign-delimiter", "chatwoot_sign_delimiter", &config.ChatwootSignDelimiter)
	envBool("chatwoot-forward-edits", "chatwoot_forward_edits", &config.ChatwootForwardEdits)
	envTrimmedList("chatwoot-events", "chatwoot_events", &config.ChatwootEvents)
	envBool("chatwoot-forward-deletes", "chatwoot_forward_deletes", &config.ChatwootForwardDeletes)
	envBool("chatwoot-message-read", "chatwoot_message_read", &config.ChatwootMessageRead)
	envBool("chatwoot-message-delete", "chatwoot_message_delete", &config.ChatwootMessageDelete)
	envBool("chatwoot-revoke-on-delete", "chatwoot_revoke_on_delete", &config.ChatwootRevokeOnDelete)

	// Settings without a corresponding flag.
	if token := viper.GetString("app_ui_github_token"); token != "" {
		config.AppUIGithubToken = token
	}
	if n := viper.GetInt("chat_storage_max_open_conns"); n > 0 {
		config.ChatStorageMaxOpenConns = n
	}
	if url := viper.GetString("chatwoot_url"); url != "" {
		config.ChatwootURL = url
	}
	if token := viper.GetString("chatwoot_api_token"); token != "" {
		config.ChatwootAPIToken = token
	}
	if viper.IsSet("chatwoot_account_id") {
		config.ChatwootAccountID = viper.GetInt("chatwoot_account_id")
	}
	if viper.IsSet("chatwoot_inbox_id") {
		config.ChatwootInboxID = viper.GetInt("chatwoot_inbox_id")
	}
	config.ChatwootForwardRESTSends = viper.GetBool("chatwoot_forward_rest_sends")
	return nil
}

func initFlags() {
	// Application flags
	rootCmd.PersistentFlags().StringVarP(
		&config.AppPort,
		"port", "p",
		config.AppPort,
		"change port number with --port <number> | example: --port=8080",
	)

	rootCmd.PersistentFlags().StringVarP(
		&config.AppHost,
		"host", "H",
		config.AppHost,
		`host to bind the server --host <string> | example: --host="127.0.0.1"`,
	)

	rootCmd.PersistentFlags().BoolVarP(
		&config.AppDebug,
		"debug", "d",
		config.AppDebug,
		"hide or displaying log with --debug <true/false> | example: --debug=true",
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappFullHistorySync,
		"full-history-sync", "",
		config.WhatsappFullHistorySync,
		`import FULL history batches and request them when pairing as Desktop --full-history-sync=<true|false> | example: --full-history-sync=true`,
	)
	rootCmd.PersistentFlags().Uint32VarP(
		&config.WhatsappFullHistoryDays,
		"full-history-days", "",
		config.WhatsappFullHistoryDays,
		`days of history requested when --full-history-sync is on | example: --full-history-days=3650`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.AppTimezone,
		"timezone", "",
		config.AppTimezone,
		`IANA timezone for chat, message and newsletter timestamps in REST and MCP responses --timezone <string> | example: --timezone="Europe/Paris"`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.AppOs,
		"os", "",
		"",
		`Full linked device name (defaults to GOWA plus the version)`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&config.AppBasicAuthCredential,
		"basic-auth", "b",
		config.AppBasicAuthCredential,
		"basic auth credential | -b=yourUsername:yourPassword",
	)
	rootCmd.PersistentFlags().BoolVar(
		&config.AppStaticsRequireAuth, "statics-require-auth", config.AppStaticsRequireAuth,
		"require the API's Basic Auth credentials for QR codes and files under /statics",
	)
	rootCmd.PersistentFlags().StringVar(&config.MediaStorage, "media-storage", config.MediaStorage,
		"storage for downloaded media (local or s3)")
	rootCmd.PersistentFlags().StringVarP(
		&config.AppBasePath,
		"base-path", "",
		config.AppBasePath,
		`base path for subpath deployment --base-path <string> | example: --base-path="/gowa"`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&config.AppTrustedProxies,
		"trusted-proxies", "",
		config.AppTrustedProxies,
		`trusted proxy IP ranges for reverse proxy deployments --trusted-proxies <string> | example: --trusted-proxies="10.0.0.5/32"`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&config.AppCORSAllowedOrigins,
		"cors-allowed-origins", "",
		config.AppCORSAllowedOrigins,
		`allowed CORS origins, any origin when empty --cors-allowed-origins <string> | example: --cors-allowed-origins="https://ui.example.com,https://ops.example.com"`,
	)

	// Web UI flags
	rootCmd.PersistentFlags().BoolVarP(
		&config.AppUIEnabled,
		"ui-enabled", "",
		config.AppUIEnabled,
		`serve the gowa-ui dashboard at "/" --ui-enabled <bool>`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.AppUIAutoUpdate,
		"ui-auto-update", "",
		config.AppUIAutoUpdate,
		`download the latest gowa-ui release at startup and periodically --ui-auto-update <bool> | disable for air-gapped deployments with a pre-seeded storages/ui cache`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.AppUIRepo,
		"ui-repo", "",
		config.AppUIRepo,
		`GitHub repository the dashboard is downloaded from --ui-repo <string> | example: --ui-repo="aldinokemal/gowa-ui"`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.AppUIAssetName,
		"ui-asset-name", "",
		config.AppUIAssetName,
		`release asset name to download --ui-asset-name <string>`,
	)
	rootCmd.PersistentFlags().DurationVarP(
		&config.AppUIUpdateInterval,
		"ui-update-interval", "",
		config.AppUIUpdateInterval,
		`how often to check for a newer dashboard release --ui-update-interval <duration> | example: --ui-update-interval=3h`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.AppUIAssetSHA256,
		"ui-asset-sha256", "",
		config.AppUIAssetSHA256,
		`supply-chain pin: only serve the dashboard whose sha256 matches --ui-asset-sha256 <hex> (see the release's .sha256 asset)`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.McpEnabled,
		"mcp-enabled", "",
		config.McpEnabled,
		`serve the MCP endpoint at /mcp --mcp-enabled <bool>`,
	)

	// Database flags
	rootCmd.PersistentFlags().StringVarP(
		&config.DBURI,
		"db-uri", "",
		config.DBURI,
		"WhatsApp session URI. A PostgreSQL URI also stores new application and OAuth data unless their SQLite databases already exist.",
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.DBKeysURI,
		"db-keys-uri", "",
		config.DBKeysURI,
		`the database uri to store the optional keys cache (by default, we'll use the same database uri). avoid in-memory storage in production. database uri --db-keys-uri <string> | example: --db-keys-uri="file:storages/whatsapp-keys.db?_foreign_keys=on"`,
	)

	rootCmd.PersistentFlags().StringVar(
		&config.ChatStorageURI, "chat-storage-uri", config.ChatStorageURI,
		"Override storage for chats, devices, schedules and Blast (keeps existing storages/chatstorage.db, otherwise uses PostgreSQL DB_URI or file:storages/chatstorage.db)",
	)

	// WhatsApp flags
	rootCmd.PersistentFlags().StringVarP(
		&config.WhatsappAutoReplyMessage,
		"autoreply", "",
		config.WhatsappAutoReplyMessage,
		`auto reply when received message --autoreply <string> | example: --autoreply="Don't reply this message"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappAutoMarkRead,
		"auto-mark-read", "",
		config.WhatsappAutoMarkRead,
		`auto mark incoming messages as read --auto-mark-read <true/false> | example: --auto-mark-read=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappAutoDownloadMedia,
		"auto-download-media", "",
		config.WhatsappAutoDownloadMedia,
		`auto download media from incoming messages --auto-download-media <true/false> | example: --auto-download-media=false`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappIgnoreStatusMedia,
		"ignore-status-media", "",
		config.WhatsappIgnoreStatusMedia,
		`ignore downloading status media --ignore-status-media <true/false> | example: --ignore-status-media=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappSendExactNumber,
		"send-exact-number", "",
		config.WhatsappSendExactNumber,
		`send only to the exact number given, and reject one that WhatsApp registered under another spelling --send-exact-number <true/false> | example: --send-exact-number=true`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&config.WhatsappWebhook,
		"webhook", "w",
		config.WhatsappWebhook,
		`forward event to webhook --webhook <string> | example: --webhook="https://yourcallback.com/callback"`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.WhatsappWebhookSecret,
		"webhook-secret", "",
		config.WhatsappWebhookSecret,
		`secure webhook request --webhook-secret <string> | example: --webhook-secret="<output of openssl rand -hex 32>"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappWebhookInsecureSkipVerify,
		"webhook-insecure-skip-verify", "",
		config.WhatsappWebhookInsecureSkipVerify,
		`skip TLS certificate verification for webhooks (INSECURE - use only for development/self-signed certs) --webhook-insecure-skip-verify <true/false> | example: --webhook-insecure-skip-verify=true`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&config.WhatsappWebhookEvents,
		"webhook-events", "",
		config.WhatsappWebhookEvents,
		`whitelist of events to forward to webhook (empty = all events except device.qr) --webhook-events <string> | example: --webhook-events="message,message.ack,group.participants"`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&config.WhatsappWebhookIgnoreJids,
		"webhook-ignore-jids", "",
		config.WhatsappWebhookIgnoreJids,
		`comma-separated WhatsApp JIDs (or "@g.us"/"@s.whatsapp.net"/"@lid" wildcards) to skip when forwarding to webhooks --webhook-ignore-jids <list> | example: --webhook-ignore-jids="@g.us,628123456789@s.whatsapp.net"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappWebhookIncludeOutgoing,
		"webhook-include-outgoing", "",
		config.WhatsappWebhookIncludeOutgoing,
		`also send messages sent through the API to the webhooks as message events with source "api" --webhook-include-outgoing <true/false> | example: --webhook-include-outgoing=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappWebhookIncludeRaw,
		"webhook-include-raw", "",
		config.WhatsappWebhookIncludeRaw,
		`add whatsmeow's message info and protojson message as "raw" to message events across all devices (may include media keys, URLs and message secrets) --webhook-include-raw <true/false> | example: --webhook-include-raw=true`,
	)
	rootCmd.PersistentFlags().IntVarP(
		&config.WhatsappWebhookMaxAttempts,
		"webhook-max-attempts", "",
		config.WhatsappWebhookMaxAttempts,
		`delivery attempts per webhook URL, the first included (1-20) --webhook-max-attempts <int> | example: --webhook-max-attempts=8`,
	)
	rootCmd.PersistentFlags().DurationVarP(
		&config.WhatsappWebhookTimeout,
		"webhook-timeout", "",
		config.WhatsappWebhookTimeout,
		`HTTP timeout of one webhook attempt --webhook-timeout <duration> | example: --webhook-timeout=15s`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&webhookHeaderEntries,
		"webhook-headers", "",
		nil,
		`extra headers for the global --webhook URLs, as "Name: value" entries --webhook-headers <string> | example: --webhook-headers="Authorization: Bearer abc"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappWebhookAllDeviceReceipts,
		"webhook-all-device-receipts", "",
		config.WhatsappWebhookAllDeviceReceipts,
		`forward receipts from all linked devices instead of only the primary device --webhook-all-device-receipts <true/false> | example: --webhook-all-device-receipts=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappWebhookDeviceMergeGlobal,
		"webhook-device-merge-global", "",
		config.WhatsappWebhookDeviceMergeGlobal,
		`also deliver a device's events to the global --webhook URLs when that device has its own webhook (default: device webhook replaces the global ones) --webhook-device-merge-global <true/false> | example: --webhook-device-merge-global=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappAutoRejectCall,
		"auto-reject-call", "",
		config.WhatsappAutoRejectCall,
		`auto reject incoming calls --auto-reject-call <true/false> | example: --auto-reject-call=true`,
	)
	rootCmd.PersistentFlags().BoolVar(&config.WhatsappVoIPEnabled, "voip-enabled", config.WhatsappVoIPEnabled, "enable direct voice and supported video calls via the signed VoIP plugin")
	rootCmd.PersistentFlags().StringVar(&config.WhatsappVoIPPluginPath, "voip-plugin-path", config.WhatsappVoIPPluginPath, "use a signed local VoIP executable instead of downloading")
	rootCmd.PersistentFlags().StringVarP(
		&config.WhatsappPresenceOnConnect,
		"presence-on-connect", "",
		config.WhatsappPresenceOnConnect,
		`presence to send on connect: "available", "unavailable", or "none" --presence-on-connect <string> | example: --presence-on-connect="unavailable"`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.WhatsappProxy,
		"whatsapp-proxy", "",
		config.WhatsappProxy,
		`outbound proxy for the WhatsApp WebSocket dialer --whatsapp-proxy <string> | example: --whatsapp-proxy="socks5://user:pass@host:1080"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.SendPacingEnabled,
		"send-pacing-enabled", "",
		config.SendPacingEnabled,
		`limit sends and new conversations per account --send-pacing-enabled <true/false> | example: --send-pacing-enabled=true`,
	)
	rootCmd.PersistentFlags().IntVarP(
		&config.SendPacingPerMinute,
		"send-pacing-per-minute", "",
		config.SendPacingPerMinute,
		`sends allowed per minute per account when pacing is enabled (0 = no cap) --send-pacing-per-minute <int> | example: --send-pacing-per-minute=15`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&sendPacingDaily,
		"send-pacing-daily-limits", "",
		"",
		`sends allowed per UTC day since pairing, the last entry repeating --send-pacing-daily-limits <list> | example: --send-pacing-daily-limits="20,40,80,160"`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&sendPacingNewChats,
		"send-pacing-new-chat-limits", "",
		"",
		`new conversations allowed per UTC day, in the same format (0 = no cap) --send-pacing-new-chat-limits <list> | example: --send-pacing-new-chat-limits="5,10,20"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.WhatsappPresencePulseEnabled,
		"presence-pulse-enabled", "",
		config.WhatsappPresencePulseEnabled,
		`enable daily presence pulse --presence-pulse-enabled <true/false> | example: --presence-pulse-enabled=true`,
	)
	rootCmd.PersistentFlags().DurationVarP(
		&config.WhatsappPresencePulseInterval,
		"presence-pulse-interval", "",
		config.WhatsappPresencePulseInterval,
		`presence pulse interval --presence-pulse-interval <duration> | example: --presence-pulse-interval=24h`,
	)
	rootCmd.PersistentFlags().DurationVarP(
		&config.WhatsappPresencePulseDuration,
		"presence-pulse-duration", "",
		config.WhatsappPresencePulseDuration,
		`duration to stay available during a presence pulse --presence-pulse-duration <duration> | example: --presence-pulse-duration=5m`,
	)

	// Chatwoot flags
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootEnabled,
		"chatwoot-enabled", "",
		config.ChatwootEnabled,
		`enable Chatwoot integration --chatwoot-enabled <true/false> | example: --chatwoot-enabled=true`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.ChatwootDeviceID,
		"chatwoot-device-id", "",
		config.ChatwootDeviceID,
		`device ID for Chatwoot outbound messages --chatwoot-device-id <string> | example: --chatwoot-device-id="my-device"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootImportMessages,
		"chatwoot-import-messages", "",
		config.ChatwootImportMessages,
		`enable message history import to Chatwoot --chatwoot-import-messages <true/false> | example: --chatwoot-import-messages=true`,
	)
	rootCmd.PersistentFlags().IntVarP(
		&config.ChatwootDaysLimitImportMessages,
		"chatwoot-days-limit-import-messages", "",
		config.ChatwootDaysLimitImportMessages,
		`days of message history to import to Chatwoot --chatwoot-days-limit-import-messages <int> | example: --chatwoot-days-limit-import-messages=7`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.ChatwootImportDBURI,
		"chatwoot-import-db-uri", "",
		config.ChatwootImportDBURI,
		`Postgres URI for direct Chatwoot history import. When set, historical sync bypasses the REST API and INSERTs directly into Chatwoot's database, preserving original WhatsApp timestamps and metadata. Live messages still use REST. Example: --chatwoot-import-db-uri="postgresql://postgres:pass@localhost:5432/chatwoot_production?sslmode=disable"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootImportPlaceholderMediaMessage,
		"chatwoot-import-placeholder-media-message", "",
		config.ChatwootImportPlaceholderMediaMessage,
		`insert a placeholder body for media messages when media download fails during direct-DB import --chatwoot-import-placeholder-media-message <true/false> | example: --chatwoot-import-placeholder-media-message=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootImportMediaWithREST,
		"chatwoot-import-media-with-rest", "",
		config.ChatwootImportMediaWithREST,
		`upload media history rows through Chatwoot REST while direct-DB import handles non-media rows --chatwoot-import-media-with-rest <true/false> | example: --chatwoot-import-media-with-rest=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootAutoCreate,
		"chatwoot-auto-create", "",
		config.ChatwootAutoCreate,
		`auto-create (or reuse) the Chatwoot API inbox on startup and resolve the inbox id automatically --chatwoot-auto-create <true/false> | example: --chatwoot-auto-create=true`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.ChatwootInboxName,
		"chatwoot-inbox-name", "",
		config.ChatwootInboxName,
		`name of the Chatwoot inbox to create/reuse when auto-create is enabled --chatwoot-inbox-name <string> | example: --chatwoot-inbox-name="WhatsApp"`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.ChatwootWebhookURL,
		"chatwoot-webhook-url", "",
		config.ChatwootWebhookURL,
		`public URL of this app's /chatwoot/webhook endpoint, registered on the auto-created inbox --chatwoot-webhook-url <string> | example: --chatwoot-webhook-url="https://my-api.com/chatwoot/webhook"`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.ChatwootWebhookSecret,
		"chatwoot-webhook-secret", "",
		config.ChatwootWebhookSecret,
		`shared secret required for incoming Chatwoot webhooks --chatwoot-webhook-secret <string> | example: --chatwoot-webhook-secret="super-secret-key"`,
	)
	rootCmd.PersistentFlags().DurationVarP(
		&config.ChatwootWebhookSignatureTolerance,
		"chatwoot-webhook-signature-tolerance", "",
		config.ChatwootWebhookSignatureTolerance,
		`maximum age (and clock skew) of the timestamp on Chatwoot's signed webhooks --chatwoot-webhook-signature-tolerance <duration> | example: --chatwoot-webhook-signature-tolerance=5m`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&config.ChatwootAllowedHosts,
		"chatwoot-allowed-hosts", "",
		config.ChatwootAllowedHosts,
		`comma-separated allowlist of Chatwoot hosts a per-device config may target (hardens SSRF surface; empty = allow any public host) --chatwoot-allowed-hosts <list> | example: --chatwoot-allowed-hosts="app.chatwoot.com,chat.example.com"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootReopenConversation,
		"chatwoot-reopen-conversation", "",
		config.ChatwootReopenConversation,
		`reuse and reopen a resolved Chatwoot conversation for a returning contact instead of opening a new one --chatwoot-reopen-conversation <true/false> | example: --chatwoot-reopen-conversation=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootConversationPending,
		"chatwoot-conversation-pending", "",
		config.ChatwootConversationPending,
		`open newly-created Chatwoot conversations in "pending" instead of "open" status --chatwoot-conversation-pending <true/false> | example: --chatwoot-conversation-pending=true`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&config.ChatwootIgnoreJids,
		"chatwoot-ignore-jids", "",
		config.ChatwootIgnoreJids,
		`comma-separated WhatsApp JIDs (or "@g.us"/"@s.whatsapp.net" wildcards) to never mirror to Chatwoot --chatwoot-ignore-jids <list> | example: --chatwoot-ignore-jids="@g.us,123@s.whatsapp.net"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootSignMsg,
		"chatwoot-sign-msg", "",
		config.ChatwootSignMsg,
		`prefix Chatwoot agent replies with the agent's name before delivery to WhatsApp --chatwoot-sign-msg <true/false> | example: --chatwoot-sign-msg=true`,
	)
	rootCmd.PersistentFlags().StringVarP(
		&config.ChatwootSignDelimiter,
		"chatwoot-sign-delimiter", "",
		config.ChatwootSignDelimiter,
		`delimiter inserted between the agent signature and the message body --chatwoot-sign-delimiter <string> | example: --chatwoot-sign-delimiter="\n\n"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootForwardEdits,
		"chatwoot-forward-edits", "",
		config.ChatwootForwardEdits,
		`mirror WhatsApp message edits into the Chatwoot conversation as threaded notes --chatwoot-forward-edits <true/false> | example: --chatwoot-forward-edits=true`,
	)
	rootCmd.PersistentFlags().StringSliceVarP(
		&config.ChatwootEvents,
		"chatwoot-events", "",
		config.ChatwootEvents,
		`whitelist of events to forward to Chatwoot (empty = follow --webhook-events) --chatwoot-events <string> | example: --chatwoot-events="message"`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootForwardDeletes,
		"chatwoot-forward-deletes", "",
		config.ChatwootForwardDeletes,
		`mirror WhatsApp delete-for-everyone events into the Chatwoot conversation as threaded notes --chatwoot-forward-deletes <true/false> | example: --chatwoot-forward-deletes=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootMessageRead,
		"chatwoot-message-read", "",
		config.ChatwootMessageRead,
		`sync read state between WhatsApp and Chatwoot for linked messages --chatwoot-message-read <true/false> | example: --chatwoot-message-read=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootMessageDelete,
		"chatwoot-message-delete", "",
		config.ChatwootMessageDelete,
		`delete linked Chatwoot/WhatsApp messages when deletion is reported by the opposite side --chatwoot-message-delete <true/false> | example: --chatwoot-message-delete=true`,
	)
	rootCmd.PersistentFlags().BoolVarP(
		&config.ChatwootRevokeOnDelete,
		"chatwoot-revoke-on-delete", "",
		config.ChatwootRevokeOnDelete,
		`revoke on WhatsApp the messages deleted in Chatwoot, without deleting in Chatwoot what WhatsApp deletes --chatwoot-revoke-on-delete <true/false> | example: --chatwoot-revoke-on-delete=true`,
	)
}

const defaultChatStorageURI = "file:storages/chatstorage.db"

func chatStorageOverride() (string, error) {
	if override := strings.Trim(config.ChatStorageURI, `"'`); override != "" {
		if !whatsapp.IsPostgresURI(override) && !strings.HasPrefix(override, "file:") {
			return "", fmt.Errorf("CHAT_STORAGE_URI must start with file:, postgres:// or postgresql://")
		}
		return override, nil
	}
	return "", nil
}

func chatStorageURI() (string, error) {
	if uri, err := chatStorageOverride(); err != nil || uri != "" {
		return uri, err
	}
	return defaultStoreURI(defaultChatStorageURI)
}

// Before PostgreSQL application storage, DB_URI only selected the session
// store. Keep each existing SQLite file independently on an in-place upgrade.
// A failed lookup must never be treated as permission to start with empty data.
func defaultStoreURI(sqliteURI string) (string, error) {
	uri, retained, err := resolveDefaultStore(sqliteURI)
	if retained {
		logrus.Infof("Keeping existing %s alongside PostgreSQL sessions", sqliteURI)
	}
	return uri, err
}

func resolveDefaultStore(sqliteURI string) (uri string, retained bool, err error) {
	if !whatsapp.IsPostgresURI(config.DBURI) {
		return sqliteURI, false, nil
	}
	existing, err := whatsapp.ExistingSQLiteFileURI(sqliteURI)
	if err != nil {
		return "", false, fmt.Errorf("check previous storage %s: %w", sqliteURI, err)
	}
	if existing != "" {
		return sqliteURI, true, nil
	}
	return config.DBURI, false, nil
}

// A fresh database must not let startup cleanup remove another store's
// queued uploads, including when switching back to SQLite.
func checkQueuedUploads(db *sql.DB, postgres bool) error {
	for dir, table := range map[string]string{"scheduled": "scheduled_sends", "blasts": "blasts"} {
		path := filepath.Join(config.PathStorages, dir)
		entries, err := os.ReadDir(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect %s: %w", path, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() || (dir == "blasts" && !usecase.IsBlastJobID(entry.Name())) {
				continue
			}
			var exists bool
			query := `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)`
			if postgres {
				query = `SELECT to_regclass($1) IS NOT NULL`
			}
			if err := db.QueryRow(query, table).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("found uploads under %s without a %s table. Restore the matching database or use a fresh storage volume", path, table)
			}
			break
		}
	}
	return nil
}

func initChatStorage() (*sql.DB, error) {
	uri, err := chatStorageURI()
	if err != nil {
		return nil, err
	}
	driver := sqlite.DriverName
	var connStr string
	if whatsapp.IsPostgresURI(uri) {
		driver = "postgres"
		connStr, err = whatsapp.PostgresDSN(uri)
		if err != nil {
			return nil, err
		}
	} else {
		if err := whatsapp.SecureSQLiteFile(uri); err != nil {
			return nil, fmt.Errorf("prepare chat storage file: %w", err)
		}
		connStr = sqlite.FormatChatStorageURI(uri, config.ChatStorageEnableWAL, config.ChatStorageEnableForeignKeys)
	}
	db, err := sql.Open(driver, connStr)
	if err != nil {
		return nil, err
	}

	// Configure connection pool
	maxConns := config.ChatStorageMaxOpenConns
	if maxConns < 1 {
		maxConns = 1
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)

	// Test connection
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	if err := checkQueuedUploads(db, driver == "postgres"); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func initApp(ctx context.Context) services {
	if config.AppDebug {
		config.WhatsappLogLevel = "DEBUG"
		logrus.SetLevel(logrus.DebugLevel)
	}

	if err := utils.CreateFolder(config.PathQrCode, config.PathSendItems, config.PathStorages, config.PathMedia, config.PathUICache); err != nil {
		logrus.Errorln(err)
	}

	db, err := initChatStorage()
	if err != nil {
		logrus.Fatalf("failed to initialize chat storage: %v", err)
	}
	repo := chatstorage.NewStorageRepositoryWithMedia(db, usecase.BlastAssetCleanup(config.PathStorages))
	if err := repo.InitializeSchema(); err != nil {
		logrus.WithError(err).Fatal("Failed to initialize chat storage schema")
	}
	if config.SendPacingEnabled && config.SendPacingPerMinute > 0 {
		if err := repo.RecoverSendSlots(ctx, time.Now()); err != nil {
			logrus.WithError(err).Fatal("Failed to recover send pacing slots")
		}
	}

	whatsappDB := whatsapp.InitWaDB(ctx, config.DBURI)
	var keysDB *sqlstore.Container
	if config.DBKeysURI != "" {
		keysDB = whatsapp.InitWaDB(ctx, config.DBKeysURI)
	}

	dm := whatsapp.InitWaCLI(ctx, whatsappDB, keysDB, repo)
	if err := dm.LoadExistingDevices(ctx); err != nil {
		logrus.WithError(err).Fatal("Failed to load WhatsApp devices")
	}

	app := usecase.NewAppService(dm, whatsapp.NotifyDeviceEvent)
	send := usecase.NewSendService(repo)
	scheduler := usecase.NewScheduleService(repo, send, dm, config.PathStorages)
	scheduler.Start(ctx)
	blasts := usecase.NewBlastService(repo, send, dm, config.PathStorages)
	blastDone, err := blasts.Start(ctx)
	if err != nil {
		logrus.WithError(err).Fatal("Failed to recover blast queue")
	}
	sendWorkersDone := make(chan struct{})
	go func() {
		<-scheduler.Done()
		<-blastDone
		close(sendWorkersDone)
	}()
	return services{
		Deps: uimcp.Deps{
			App:        app,
			Chat:       usecase.NewChatService(repo),
			Send:       usecase.NewScheduledSendService(send, scheduler),
			Schedule:   scheduler,
			User:       usecase.NewUserService(repo),
			Message:    usecase.NewMessageService(repo),
			Group:      usecase.NewGroupService(send),
			Newsletter: usecase.NewNewsletterService(),
		},
		Call:            usecase.NewCallService(repo),
		Device:          usecase.NewDeviceService(dm, app, whatsapp.NotifyDeviceEvent),
		dm:              dm,
		repo:            repo,
		db:              db,
		Blast:           blasts,
		sendWorkersDone: sendWorkersDone,
		waitSends:       send.Wait,
	}
}

// Report commands own both output streams. Cobra may include flag values
// and positional arguments in its errors, so never print those errors.
func configureReportCommand(cmd *cobra.Command, name, mode string) {
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.Args = cobra.NoArgs
	cmd.Annotations = map[string]string{"reportCommand": name, "reportMode": mode}
	cmd.Flags().Bool("json", false, "Print one JSON report")
}

type reportExit int

func (code reportExit) Error() string { return "command report completed with nonzero status" }

func writeReport(cmd *cobra.Command, report cli.Report) error {
	jsonMode, _ := cmd.Flags().GetBool("json")
	if code := renderReport(cmd, report, jsonMode); code != 0 {
		return reportExit(code)
	}
	return nil
}

func renderReport(cmd *cobra.Command, report cli.Report, jsonMode bool) int {
	if err := cli.Write(cmd.OutOrStdout(), report, jsonMode); err != nil {
		return 3
	}
	return cli.ExitCode(report)
}

// Prefer the parsed setting. After a parse failure, recover a later --json
// on a best-effort basis, skipping values consumed by known flags.
func usageJSON(cmd *cobra.Command, args []string) bool {
	flags := cmd.Flags()
	if flags.Changed("json") {
		enabled, _ := flags.GetBool("json")
		return enabled
	}
	enabled := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if arg == "--json" {
			enabled = true
		} else if value, ok := strings.CutPrefix(arg, "--json="); ok {
			b, err := strconv.ParseBool(value)
			enabled = err != nil || b
		} else if name, ok := strings.CutPrefix(arg, "--"); ok {
			if flag := flags.Lookup(name); flag != nil && flag.NoOptDefVal == "" {
				i++
			}
		} else if len(arg) == 2 && arg[0] == '-' {
			if flag := flags.ShorthandLookup(arg[1:]); flag != nil && flag.NoOptDefVal == "" {
				i++
			}
		}
	}
	return enabled
}

// Execute preserves Cobra's legacy output and status for ordinary commands.
func Execute() {
	cmd, err := rootCmd.ExecuteC()
	if err == nil {
		return
	}
	if code, ok := err.(reportExit); ok {
		os.Exit(int(code))
	}
	if name := cmd.Annotations["reportCommand"]; name != "" {
		report := cli.NewReport(name, cmd.Annotations["reportMode"], "correct_arguments", cli.Check{
			ID: "arguments", Status: "fail", Code: "INVALID_ARGUMENTS", Action: "correct_arguments",
		})
		report.Status = "usage_error"
		os.Exit(renderReport(cmd, report, usageJSON(cmd, os.Args[1:])))
	}
	os.Exit(1)
}
