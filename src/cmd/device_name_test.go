package cmd

import (
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestLoadDeviceName(t *testing.T) {
	oldOS, oldName := config.AppOs, config.DeviceName
	defer func() { config.AppOs, config.DeviceName = oldOS, oldName }()
	fallback := "GOWA " + config.AppVersion
	for _, tc := range []struct{ env, flag, os, name string }{
		{"", "", "GOWA", fallback},
		{"   ", "", "GOWA", fallback},
		{"GOWA", "", "GOWA", "GOWA"},
		{"Office", "", "Office", "Office"},
		{"Office", "--os=Head Office", "Head Office", "Head Office"},
		{"Office", "--os=", "GOWA", fallback},
	} {
		cmd := &cobra.Command{}
		cmd.PersistentFlags().StringVar(&config.AppOs, "os", "GOWA", "")
		if tc.flag != "" {
			require.NoError(t, cmd.ParseFlags([]string{tc.flag}))
		}
		loadDeviceName(cmd, tc.env)
		require.Equal(t, tc.os, config.AppOs)
		require.Equal(t, tc.name, config.DeviceName)
	}
}
