package cmd

import (
	"errors"
	"os"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/setup"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func init() {
	cmd := &cobra.Command{
		Use:     "setup",
		Aliases: []string{"init"},
		Short:   "Preview a new private project in the current directory",
		RunE:    runSetup,
	}
	cmd.Flags().String("target", "native", "Deployment target (native or compose)")
	cmd.Flags().StringArray("integration", nil, "Add n8n (GOWA_SETUP_WEBHOOK_URL) or mcp (GOWA_SETUP_MCP_ISSUER), repeat once per integration")
	cmd.Flags().String("database", "sqlite", "Database (sqlite or postgres using GOWA_SETUP_DB_URI)")
	cmd.Flags().Bool("dry-run", false, "Preview without creating files (default)")
	cmd.Flags().Bool("apply", false, "Create new configuration files without starting the server")
	cmd.MarkFlagsMutuallyExclusive("dry-run", "apply")
	configureReportCommand(cmd, "setup", "preview")
	rootCmd.AddCommand(cmd)
}

func runSetup(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	target, _ := flags.GetString("target")
	database, _ := flags.GetString("database")
	apply, _ := flags.GetBool("apply")
	inherited := false
	cmd.InheritedFlags().VisitAll(func(f *pflag.Flag) { inherited = inherited || f.Changed })
	if inherited || (target != "native" && target != "compose") || (database != "sqlite" && database != "postgres") {
		return errors.New("unsupported setup options")
	}
	opts := setup.Options{Target: target, Database: database, Version: config.AppVersion}
	opts.Integrations, _ = flags.GetStringArray("integration")
	for _, name := range opts.Integrations {
		switch name {
		case "n8n":
			opts.WebhookURL = os.Getenv("GOWA_SETUP_WEBHOOK_URL")
		case "mcp":
			opts.Issuer = os.Getenv("GOWA_SETUP_MCP_ISSUER")
		default:
			return errors.New("unsupported integration")
		}
	}
	if database == "postgres" {
		opts.DBURI = os.Getenv("GOWA_SETUP_DB_URI")
	}

	mode, next, code, prepare := "preview", "apply_setup", "SETUP_READY", setup.Preview
	if apply {
		mode, next, code, prepare = "apply", "run_doctor", "SETUP_CREATED", setup.Apply
	}
	plan, err := prepare(".", opts)
	check := cli.Check{ID: "setup", Status: "fail"}
	switch err {
	case nil:
		if plan.Files[0].Action == "unchanged" {
			code, next = "UNCHANGED", "run_doctor"
		}
		check.Status, check.Code = "pass", code
	case setup.ErrDuplicate:
		return err
	case setup.ErrConflict:
		check.Code, check.Action = "SETUP_CONFLICT", "review_existing"
		for i := range plan.Files {
			plan.Files[i].Action = "conflict"
		}
	case setup.ErrPartial:
		check.Code, check.Action = "SETUP_PARTIAL", "inspect_files"
	case setup.ErrInput, setup.ErrShadow:
		check.Code = "SETUP_INVALID"
	default:
		check.Code, check.Action = "SETUP_IO", "stop"
	}
	report := cli.NewReport("setup", mode, next, append(plan.Checks, check)...)
	report.Files = plan.Files
	if err == setup.ErrPartial || check.Code == "SETUP_IO" {
		report.Status = "error"
	}
	return writeReport(cmd, report)
}
