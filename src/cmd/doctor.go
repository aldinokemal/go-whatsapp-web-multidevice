package cmd

import (
	"errors"
	"os"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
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
		Short: "Check the local installation without starting the server",
		RunE:  runDoctor,
	}
	configureReportCommand(doctor, "doctor", "offline")
	rootCmd.AddCommand(doctor)
}

func runDoctor(cmd *cobra.Command, _ []string) error {
	return writeReport(cmd, cli.NewReport("doctor", "offline", "verify_server", localChecks()...))
}

func localChecks() []cli.Check {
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
	return append(checks, doctor.CheckLocal(s)...)
}

func loadDoctorSettings() error {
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
