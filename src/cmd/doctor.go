package cmd

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/doctor"
	mcpoauth "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func init() {
	doctor := &cobra.Command{
		Use:   "doctor",
		Short: "Check the local installation or probe an explicit running server",
		RunE:  runDoctor,
	}
	doctor.Flags().Bool("check-postgres", false, "Ping configured PostgreSQL stores (five seconds total)")
	doctor.Flags().String("server", "", "Probe an HTTPS base URL or literal loopback HTTP URL using GOWA_CLI_AUTH (user:password)")
	doctor.Flags().String("device", "", "Check a specific device slot on --server using GOWA_CLI_DEVICE_API_KEY when provided")
	doctor.Flags().Bool("local-auth", false, "Use local credentials only on a loopback --server matching the bind address, port and base path")
	doctor.Flags().Duration("timeout", 5*time.Second, "Total --server probe timeout (maximum 30s)")
	configureReportCommand(doctor, "doctor", "offline")
	rootCmd.AddCommand(doctor)
}

func runDoctor(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	if flags.Changed("server") {
		return runServerDoctor(cmd)
	}
	if flags.Changed("device") || flags.Changed("local-auth") || flags.Changed("timeout") {
		return errors.New("server options require --server")
	}
	mode := "offline"
	enabled, _ := cmd.Flags().GetBool("check-postgres")
	if enabled {
		mode = "postgres"
	}
	return writeReport(cmd, cli.NewReport("doctor", mode, "verify_server", localChecks(cmd.Context(), enabled)...))
}

func runServerDoctor(cmd *cobra.Command) error {
	flags := cmd.Flags()
	cmd.Annotations["reportMode"] = "server"
	base, _ := flags.GetString("server")
	id, _ := flags.GetString("device")
	local, _ := flags.GetBool("local-auth")
	timeout, _ := flags.GetDuration("timeout")
	target := doctor.ServerTarget{BaseURL: base, DeviceID: id, Credential: os.Getenv("GOWA_CLI_AUTH")}
	if id != "" {
		target.DeviceAPIKey = os.Getenv("GOWA_CLI_DEVICE_API_KEY")
	}
	if flags.Changed("check-postgres") || flags.Changed("basic-auth") || (local && target.Credential != "") ||
		timeout <= 0 || timeout > 30*time.Second || (flags.Changed("device") && id == "") || !target.Valid() {
		return errors.New("unsupported server options")
	}
	if local {
		target.Credential = localServerCredential(cmd, target)
		if target.Credential == "" {
			return writeReport(cmd, cli.NewReport("doctor", "server", "review_config", cli.Check{ID: "auth", Status: "fail", Code: "SERVER_AUTH_INVALID"}))
		}
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
	defer cancel()
	next := "none"
	if id == "" {
		next = "select_device"
	}
	return writeReport(cmd, cli.NewReport("doctor", "server", next, doctor.CheckServer(ctx, http.DefaultClient, target)...))
}

// Read just the settings needed to authorize a local credential. Unrelated
// database, media and other server startup options must not block the probe.
func localServerCredential(cmd *cobra.Command, target doctor.ServerTarget) string {
	if readDoctorEnv() != nil {
		return ""
	}
	host, port, base := config.AppHost, config.AppPort, config.AppBasePath
	if value := viper.GetString("app_host"); value != "" && !cmd.Flags().Changed("host") {
		host = value
	}
	if value := viper.GetString("app_port"); value != "" && !cmd.Flags().Changed("port") {
		port = value
	}
	if value := viper.GetString("app_base_path"); value != "" && !cmd.Flags().Changed("base-path") {
		base = value
	}
	if !target.MatchesLocal(host, port, base) {
		return ""
	}
	return viper.GetString("app_basic_auth")
}

type postgresProbe func(context.Context, []doctor.Store) []cli.Check

func localChecks(ctx context.Context, checkPostgres bool) []cli.Check {
	if _, err := os.Getwd(); err != nil {
		return []cli.Check{{ID: "workdir", Status: "fail", Code: "WORKDIR_UNAVAILABLE", Action: "inspect_files"}}
	}
	checks := []cli.Check{{ID: "workdir", Status: "pass", Code: "WORKDIR_OK"}}
	if err := loadDoctorSettings(); err != nil {
		return append(checks,
			cli.Check{ID: "config", Status: "fail", Code: "CONFIG_INVALID"},
			cli.Check{ID: "local", Status: "skip", Code: "CONFIG_UNAVAILABLE"},
		)
	}
	checks = append(checks, cli.Check{ID: "config", Status: "pass", Code: "CONFIG_OK"})
	accounts, parseErr := parseBasicAuthAccounts(config.AppBasicAuthCredential)
	complete := basicAuthComplete(config.AppBasicAuthCredential)
	oauth := config.McpEnabled && config.McpOAuthEnabled
	allowed := parseErr == nil && unauthenticatedBindAllowed(config.AppHost, complete, config.AppAllowUnauthenticated) &&
		(complete || (!config.AppStaticsRequireAuth && !oauth))
	_, mediaErr := configuredMediaStore()
	s := doctor.Settings{
		Host:             config.AppHost,
		Port:             config.AppPort,
		AuthAllowed:      allowed,
		AuthComplete:     complete,
		SamplePassword:   accounts.hasSamplePassword(),
		ProtectedStatics: config.AppStaticsRequireAuth,
		OAuthEnabled:     oauth,
		OAuthValid:       oauth && validateOAuthURLs() == nil,
		WebhookEnabled:   len(config.WhatsappWebhook) != 0,
		WebhookValid:     validGlobalWebhookURLs(config.WhatsappWebhook),
		UnstableKey:      config.WebhookSecretUnusable(config.WhatsappWebhookSecret),
		MediaValid:       mediaErr == nil,
	}
	checks = append(checks, doctor.CheckLocal(s)...)
	for _, c := range checks {
		if c.Status == "fail" {
			checkPostgres = false
			break
		}
	}
	return append(checks, storageChecks(ctx, checkPostgres, doctor.CheckPostgres)...)
}

func validGlobalWebhookURLs(urls []string) bool {
	// Flags and environment loading already split the list. A quoted CSV
	// field can contain a literal comma that belongs to the URL.
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if raw != strings.TrimSpace(raw) || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return false
		}
	}
	return true
}

func readDoctorEnv() error {
	// Mirror Viper's extension-first search, then pin the file we inspected.
	// Blindly calling ReadInConfig can block on a FIFO such as .env.yaml.
	viper.AutomaticEnv()
	viper.SetConfigType("env")
	for i := 0; i <= len(viper.SupportedExts); i++ {
		name := ".env"
		if i < len(viper.SupportedExts) {
			name += "." + viper.SupportedExts[i]
		}
		info, err := os.Stat(name)
		if errors.Is(err, os.ErrNotExist) {
			if _, linkErr := os.Lstat(name); errors.Is(linkErr, os.ErrNotExist) {
				continue
			}
		}
		if err != nil {
			return err
		}
		if info.IsDir() && name != ".env" {
			continue
		}
		if !info.Mode().IsRegular() {
			return errors.New("expected a regular configuration file")
		}
		viper.SetConfigFile(name)
		return viper.ReadInConfig()
	}
	return nil
}

func loadDoctorSettings() error {
	if err := readDoctorEnv(); err != nil {
		return err
	}
	if err := applyEnvSettings(); err != nil {
		return err
	}
	loadMcpOAuthEnvConfig()
	loadHTTPHardeningConfig()
	return nil
}

func validateOAuthURLs() error {
	resource := strings.TrimSpace(config.McpOAuthResourceURL)
	if resource == "" {
		var err error
		resource, err = mcpoauth.DefaultResourceURL(config.McpOAuthIssuerURL, config.AppBasePath)
		if err != nil {
			return err
		}
	}
	return mcpoauth.ValidatePublicURLs(config.McpOAuthIssuerURL, resource)
}

func storageChecks(ctx context.Context, checkPostgres bool, probe postgresProbe) []cli.Check {
	keys := config.DBKeysURI
	if keys == "" {
		keys = config.DBURI
	}
	chat, chatErr := chatStorageOverride()
	stores := []doctor.Store{
		{Role: "session", URI: config.DBURI},
		{Role: "keys", URI: keys},
		{Role: "chat", URI: chat},
		{Role: "oauth", URI: mcpOAuthStorageOverride()},
	}
	var checks []cli.Check
	valid := true
	for i := range stores {
		store := &stores[i]
		c := cli.Check{ID: "storage." + store.Role, Status: "pass", Code: "STORE_SELECTED"}
		var err error
		var retained bool
		switch {
		case store.Role == "chat" && chatErr == nil && store.URI == "":
			store.URI, retained, err = resolveDefaultStore(defaultChatStorageURI)
		case store.Role == "oauth" && store.URI == "":
			store.URI, retained, err = resolveDefaultStore(mcpoauth.DefaultStorageURI)
		}
		uri := strings.Trim(store.URI, `"'`)
		switch {
		case err != nil:
			c.Status, c.Code, c.Action = "fail", "STORE_PATH_UNREADABLE", "inspect_files"
		case whatsapp.IsPostgresURI(uri):
			c.Backend = "postgres"
			if _, err := whatsapp.PostgresDSN(uri); err != nil {
				c.Status, c.Code = "fail", "STORE_URI_INVALID"
			}
		case strings.HasPrefix(uri, "file:") || (store.Role == "oauth" && !strings.Contains(uri, "://")):
			c.Backend = "sqlite"
			required := store.Role != "oauth" || (config.McpEnabled && config.McpOAuthEnabled)
			if err := whatsapp.CheckSQLiteFile(uri, required); err != nil {
				c.Status, c.Code, c.Action = "fail", "STORE_PATH_UNREADABLE", "inspect_files"
			} else if retained {
				c.Status, c.Code = "warn", "SQLITE_RETAINED"
			}
		default:
			c.Status, c.Code = "fail", "STORE_URI_INVALID"
		}
		checks = append(checks, c)
		valid = valid && c.Status != "fail"
	}
	for _, dir := range []string{"scheduled", "blasts"} {
		info, err := os.Stat(filepath.Join(config.PathStorages, dir))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			checks = append(checks, cli.Check{ID: dir, Status: "fail", Code: "STORE_PATH_UNREADABLE", Action: "inspect_files"})
			valid = false
		} else {
			checks = append(checks, cli.Check{ID: dir, Status: "warn", Code: "UPLOADS_UNVERIFIED"})
		}
	}
	if checkPostgres && valid {
		checks = append(checks, probe(ctx, stores)...)
	}
	return checks
}
