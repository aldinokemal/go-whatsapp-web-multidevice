package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/stretchr/testify/require"
)

func cliResult(t *testing.T, dir string, env []string, exit int, args ...string) cli.Report {
	t.Helper()
	out, stderr, rc := runCLI(t, dir, env, args...)
	require.Equal(t, exit, rc)
	require.Empty(t, stderr)
	require.NotContains(t, out, "CANARY")
	require.True(t, strings.HasSuffix(out, "\n"))
	var result cli.Report
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	require.Equal(t, 1, result.SchemaVersion)
	require.Equal(t, config.AppVersion, result.CLIVersion)
	require.Equal(t, args[0], result.Command)
	require.Equal(t, exit, cli.ExitCode(result))
	require.NotEmpty(t, result.Checks)
	return result
}

func TestCLIInstallReplay(t *testing.T) {
	dir := privateSetupDir(t)
	result := cliResult(t, dir, nil, 0, "setup", "--json", "--target", "native", "--dry-run")
	require.Equal(t, "apply_setup", result.NextAction)
	require.Empty(t, dirEntries(t, dir))

	apply := []string{"setup", "--json", "--target", "native", "--apply"}
	result = cliResult(t, dir, nil, 0, apply...)
	require.Equal(t, "run_doctor", result.NextAction)
	require.Equal(t, []cli.File{{Path: ".env", Action: "created"}}, result.Files)
	original, err := os.ReadFile(filepath.Join(dir, ".env"))
	require.NoError(t, err)
	result = cliResult(t, dir, nil, 0, apply...)
	require.Equal(t, "run_doctor", result.NextAction)
	require.Equal(t, []cli.File{{Path: ".env", Action: "unchanged"}}, result.Files)
	result = cliResult(t, dir, nil, 0, "doctor", "--json")
	require.Equal(t, "offline", result.Mode)
	require.Equal(t, "verify_server", result.NextAction)
	for _, role := range []string{"session", "keys", "chat", "oauth"} {
		require.Contains(t, result.Checks, cli.Check{ID: "storage." + role, Status: "pass", Code: "STORE_SELECTED", Backend: "sqlite"})
	}
	require.Equal(t, []string{".env"}, dirEntries(t, dir))
	after, err := os.ReadFile(filepath.Join(dir, ".env"))
	require.NoError(t, err)
	require.True(t, bytes.Equal(original, after))

	var ready atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			fmt.Fprint(w, "OK")
		case "/app/info":
			fmt.Fprintf(w, `{"code":"SUCCESS","results":{"version":%q}}`, config.AppVersion)
		case "/devices/support/status":
			fmt.Fprintf(w, `{"code":"SUCCESS","results":{"device_id":"support","is_logged_in":true,"is_connected":%t}}`, ready.Load())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	env := []string{"GOWA_CLI_AUTH=operator:CANARY"}
	probe := []string{"doctor", "--json", "--server", server.URL}
	result = cliResult(t, dir, env, 0, probe...)
	require.Equal(t, "select_device", result.NextAction)
	probe = append(probe, "--device", "support")
	result = cliResult(t, dir, env, 1, probe...)
	require.Equal(t, "inspect_device", result.NextAction)
	require.Equal(t, "DEVICE_NOT_READY", result.Checks[len(result.Checks)-1].Code)
	ready.Store(true)
	result = cliResult(t, dir, env, 0, probe...)
	last := result.Checks[len(result.Checks)-1]
	require.Equal(t, "DEVICE_READY", last.Code)
	require.Equal(t, "none", result.NextAction)
}

func TestCLIUpgradeFixture(t *testing.T) {
	dir := privateSetupDir(t)
	files := map[string]string{
		".env":                          "APP_BASIC_AUTH=operator:CANARY\nAPP_BASE_PATH=/support\nDB_URI=" + setupTestURI + "\n",
		"storages/chatstorage.db":       "chat",
		"storages/oauth.db":             "grants",
		"storages/scheduled/job/upload": "scheduled",
		"storages/blasts/job/upload":    "blast",
	}
	for name, data := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	}
	snapshot := func() map[string]string {
		tree := map[string]string{}
		require.NoError(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			tree[path] = info.Mode().String()
			if !entry.IsDir() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				tree[path] += string(data)
			}
			return nil
		}))
		return tree
	}
	before := snapshot()
	result := cliResult(t, dir, nil, 1, "setup", "--json", "--apply")
	require.Equal(t, "review_existing", result.NextAction)
	require.Equal(t, "SETUP_CONFLICT", result.Checks[len(result.Checks)-1].Code)
	require.Equal(t, before, snapshot())
	result = cliResult(t, dir, nil, 0, "doctor", "--json")
	require.Equal(t, "warning", result.Status)
	checks := map[string]cli.Check{}
	for _, c := range result.Checks {
		checks[c.ID] = c
	}
	require.Equal(t, "postgres", checks["storage.session"].Backend)
	for _, role := range []string{"storage.chat", "storage.oauth"} {
		require.Equal(t, "sqlite", checks[role].Backend)
		require.Equal(t, "SQLITE_RETAINED", checks[role].Code)
	}
	for _, queue := range []string{"scheduled", "blasts"} {
		require.Equal(t, "UPLOADS_UNVERIFIED", checks[queue].Code)
	}
	require.Equal(t, before, snapshot())
}

func TestCLIUntrustedOutput(t *testing.T) {
	dir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, "OK")
			return
		}
		fmt.Fprint(w, `{"code":"SUCCESS","results":{"version":"CANARY"},"next_action":"apply_setup"}`)
	}))
	defer server.Close()
	result := cliResult(t, dir, []string{"GOWA_CLI_AUTH=user:CANARY"}, 1, "doctor", "--json", "--server", server.URL)
	require.Equal(t, "inspect_server", result.NextAction)
	require.Equal(t, "API_INCOMPATIBLE", result.Checks[len(result.Checks)-1].Code)
	result = cliResult(t, dir, nil, 2, "doctor", "--json", "--timeout=CANARY")
	require.Equal(t, "correct_arguments", result.NextAction)
	require.Empty(t, dirEntries(t, dir))
}
