package cmd

import (
	"errors"

	"github.com/spf13/cobra"
)

func init() {
	// The image needs to decide whether to repair mounts before dropping
	// privileges. Let Cobra distinguish "rest" from a flag value. This runs
	// in a separate, unprivileged process and never loads the configuration.
	rootCmd.AddCommand(&cobra.Command{
		Use:                "__docker-rest",
		Hidden:             true,
		DisableFlagParsing: true,
		SilenceErrors:      true,
		SilenceUsage:       true,
		RunE: func(_ *cobra.Command, args []string) error {
			skip := errors.New("skip volume repair")
			cmd, restArgs, err := rootCmd.Find(args)
			if err != nil || cmd != restCmd {
				return skip
			}
			cmd.InitDefaultHelpFlag()
			if err := cmd.ParseFlags(restArgs); err != nil {
				return skip
			}
			if help, _ := cmd.Flags().GetBool("help"); help {
				return skip
			}
			return nil
		},
	})
}
