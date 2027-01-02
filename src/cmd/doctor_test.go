package cmd

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestDoctorProtocol(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	const contents = "APP_HOST=127.0.0.1\nWHATSAPP_WEBHOOK_SECRET=CANARY\n"
	require.NoError(t, os.WriteFile(path, []byte(contents), 0600))
	out, e, rc := runCLI(t, dir, nil, "doctor", "--json")
	require.Equal(t, 0, rc)
	require.Empty(t, e)
	require.Equal(t, 1, strings.Count(out, "\n"))
	require.True(t, strings.HasSuffix(out, "\n"))
	require.NotContains(t, out, "CANARY")
	var result struct {
		Schema                int    `json:"schema_version"`
		Version               string `json:"cli_version"`
		Command, Mode, Status string
		Checks                []struct{ ID, Code, Status string }
		Action                string `json:"next_action"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	require.Equal(t, 1, result.Schema)
	require.Equal(t, config.AppVersion, result.Version)
	require.Equal(t, "doctor", result.Command)
	require.Equal(t, "offline", result.Mode)
	require.Contains(t, []string{"ok", "warning"}, result.Status)
	require.Equal(t, "verify_server", result.Action)
	require.NotEmpty(t, result.Checks)
	require.Equal(t, "WORKDIR_OK", result.Checks[0].Code)
	for _, flag := range []string{"--help", "--json=false"} {
		out, e, rc = runCLI(t, dir, nil, "doctor", "--basic-auth=user:CANARY", flag)
		require.Equal(t, 0, rc)
		require.Empty(t, e)
		require.NotContains(t, out, "CANARY")
		if flag == "--help" {
			require.Contains(t, out, "--json")
		} else {
			require.Contains(t, out, "WORKDIR_OK")
		}
	}
	require.Equal(t, []string{".env"}, dirEntries(t, dir))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, contents, string(data))
}

func TestDoctorUsage(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"--bad=CANARY", "--json"},
		{"--json", "--bad=CANARY"},
		{"--json", "--host", "--json=false", "--bad=CANARY"},
		{"--debug=CANARY", "--json"},
		{"--json=CANARY"},
		{"CANARY", "--json"}} {
		out, e, rc := runCLI(t, dir, nil, append([]string{"doctor"}, args...)...)
		require.Equal(t, 2, rc)
		require.Empty(t, e)
		require.NotContains(t, out+e, "CANARY")
		require.True(t, json.Valid([]byte(out)))
		require.Contains(t, out, `"status":"usage_error"`)
		require.Contains(t, out, `"next_action":"correct_arguments"`)
		require.Empty(t, dirEntries(t, dir))
	}
}

type failedOutput struct{ calls int }

func (w *failedOutput) Write([]byte) (int, error) {
	w.calls++
	return 0, io.ErrClosedPipe
}

func TestReportWriteFailure(t *testing.T) {
	cmd := &cobra.Command{}
	configureReportCommand(cmd, "doctor", "offline")
	require.NoError(t, cmd.ParseFlags([]string{"--json"}))
	w := &failedOutput{}
	cmd.SetOut(w)
	require.Equal(t, reportExit(3), writeReport(cmd, cli.Report{Status: "failed"}))
	require.Equal(t, 1, w.calls)
}

func TestDoctorUsageJSONAsValue(t *testing.T) {
	for _, flag := range []string{"--host", "-H"} {
		out, e, rc := runCLI(t, t.TempDir(), nil, "doctor", "--bad=CANARY", flag, "--json")
		require.Equal(t, 2, rc)
		require.Empty(t, e)
		require.NotContains(t, out, "CANARY")
		require.False(t, json.Valid([]byte(out)))
		require.Contains(t, out, "INVALID_ARGUMENTS")
	}
}
