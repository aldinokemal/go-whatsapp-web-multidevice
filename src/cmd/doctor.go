package cmd

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/doctor"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	mcpoauth "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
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
	doctor.Flags().String("device", "", "Check a specific device slot on --server")
	doctor.Flags().Bool("local-auth", false, "Use the single configured Basic Auth account on matching loopback --server")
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
	port, base := config.AppPort, config.AppBasePath
	if value := viper.GetString("app_port"); value != "" && !cmd.Flags().Changed("port") {
		port = value
	}
	if value := viper.GetString("app_base_path"); value != "" && !cmd.Flags().Changed("base-path") {
		base = value
	}
	if !target.MatchesLocal(port, base) {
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
	webhook := strings.Join(config.WhatsappWebhook, ",")
	s := doctor.Settings{
		Host:             config.AppHost,
		Port:             config.AppPort,
		AuthAllowed:      allowed,
		AuthComplete:     complete,
		SamplePassword:   accounts.hasSamplePassword(),
		ProtectedStatics: config.AppStaticsRequireAuth,
		OAuthEnabled:     oauth,
		OAuthValid:       oauth && validateOAuthURLs() == nil,
		WebhookEnabled:   strings.Trim(webhook, ", \t\r\n") != "",
		WebhookValid:     validations.ValidateWebhookURLs(webhook) == nil,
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

func readDoctorEnv() error {
	// Viper may treat an inaccessible file or directory as missing.
	if info, err := os.Stat(".env"); err == nil && !info.Mode().IsRegular() {
		return errors.New("expected a regular .env file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := utils.LoadConfig("."); err != nil {
		var missing viper.ConfigFileNotFoundError
		if !errors.As(err, &missing) {
			return err
		}
		if _, statErr := os.Lstat(".env"); !errors.Is(statErr, os.ErrNotExist) {
			return err
		}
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
