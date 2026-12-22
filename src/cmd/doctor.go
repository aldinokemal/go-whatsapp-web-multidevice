package cmd

import (
	"os"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/spf13/cobra"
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
	check := cli.Check{ID: "workdir", Status: "pass", Code: "WORKDIR_OK"}
	if _, err := os.Getwd(); err != nil {
		check = cli.Check{ID: "workdir", Status: "fail", Code: "WORKDIR_UNAVAILABLE", Action: "inspect_files"}
	}
	return writeReport(cmd, cli.NewReport("doctor", "offline", "verify_server", check))
}
