package cmd

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/stretchr/testify/require"
)

func privateSetupDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Chmod(dir, 0700))
	}
	return dir
}

func TestSetupProjectPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses inherited ACLs")
	}
	for _, mode := range []os.FileMode{0755, 0750, 0700} {
		t.Run(mode.String(), func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.Chmod(dir, mode))
			for _, action := range []string{"--dry-run", "--apply"} {
				out, stderr, rc := runCLI(t, dir, nil, "setup", "--json", action)
				require.Empty(t, stderr)
				info, err := os.Stat(dir)
				require.NoError(t, err)
				require.Equal(t, mode, info.Mode().Perm())
				if mode != 0700 {
					require.Equal(t, 1, rc)
					require.Contains(t, out, "SETUP_CONFLICT")
					require.Contains(t, out, "0700")
					require.Empty(t, dirEntries(t, dir))
				} else {
					require.Zero(t, rc)
					if action == "--apply" {
						require.Equal(t, []string{".env"}, dirEntries(t, dir))
					}
				}
			}
		})
	}
}

func TestSetupPreview(t *testing.T) {
	dir := privateSetupDir(t)
	for _, args := range [][]string{{"setup", "--json"}, {"init", "--json", "--dry-run", "--target=native", "--database=sqlite"}} {
		out, stderr, rc := runCLI(t, dir, []string{"GOWA_SETUP_DB_URI=CANARY"}, args...)
		require.Zero(t, rc)
		require.Empty(t, stderr)
		require.NotContains(t, out, "CANARY")
		var report cli.Report
		require.NoError(t, json.Unmarshal([]byte(out), &report))
		require.Equal(t, "setup", report.Command)
		require.Equal(t, "preview", report.Mode)
		require.Equal(t, "apply_setup", report.NextAction)
		require.Equal(t, []cli.File{{Path: ".env", Action: "create"}}, report.Files)
	}
	for _, args := range [][]string{{"--dry-run", "--apply"}, {"--target=CANARY"}, {"--database=CANARY"}, {"--host=CANARY"}, {"--debug=false"}, {"--basic-auth", "admin:CANARY"}} {
		out, stderr, rc := runCLI(t, dir, nil, append([]string{"setup", "--json"}, args...)...)
		require.Equal(t, 2, rc)
		require.Empty(t, stderr)
		require.Contains(t, out, "INVALID_ARGUMENTS")
		require.NotContains(t, out, "CANARY")
	}
	require.Empty(t, dirEntries(t, dir))
}

const setupTestURI = "postgresql://user:CANARY%23@postgres:5432/gowa?sslmode=require&application_name=gowa"

func TestSetupReplay(t *testing.T) {
	for _, db := range []string{"sqlite", "postgres"} {
		t.Run(db, func(t *testing.T) {
			dir := privateSetupDir(t)
			env := []string{"GOWA_SETUP_DB_URI=" + setupTestURI}
			args := []string{"init", "--json", "--apply", "--database", db}
			out, e, rc := runCLI(t, dir, env, args...)
			require.Zero(t, rc)
			require.Empty(t, e)
			require.Contains(t, out, "run_doctor")
			require.Contains(t, out, `"action":"created"`)
			require.Equal(t, []string{".env"}, dirEntries(t, dir))
			path := filepath.Join(dir, ".env")
			original, err := os.ReadFile(path)
			require.NoError(t, err)
			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0600), info.Mode().Perm())
			} else {
				require.Contains(t, out, "ACL")
			}
			helper := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSetupLoader$")
			helper.Dir = dir
			helper.Env = []string{"GOWA_SETUP_TEST_DB=" + db}
			require.NoError(t, helper.Run())

			require.NoError(t, os.MkdirAll(filepath.Join(dir, "storages", "ui"), 0700))
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "statics", "media"), 0700))
			preview, e1, rc := runCLI(t, dir, env, "setup", "--json", "--database", db)
			require.Zero(t, rc)
			require.Empty(t, e1)
			require.Contains(t, preview, "UNCHANGED")
			require.Contains(t, preview, "run_doctor")
			retry, e2, rc := runCLI(t, dir, env, args...)
			require.Zero(t, rc)
			require.Empty(t, e2)
			require.Contains(t, retry, "UNCHANGED")
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.True(t, bytes.Equal(original, after))
			logs := out + e + preview + e1 + retry + e2
			require.NotContains(t, logs, "CANARY")
			for _, key := range []string{"APP_BASIC_AUTH=admin:", "WHATSAPP_WEBHOOK_SECRET="} {
				_, tail, ok := strings.Cut(string(original), key)
				require.True(t, ok)
				secret, _, _ := strings.Cut(tail, "\n")
				require.False(t, strings.Contains(logs, secret))
			}
			if db == "postgres" {
				out, e, rc = runCLI(t, dir, []string{"GOWA_SETUP_DB_URI=" + setupTestURI + "2"}, args...)
				require.Equal(t, 1, rc)
				require.Contains(t, out, "SETUP_CONFLICT")
				require.NotContains(t, out+e, "CANARY")
			}
		})
	}
}

func TestSetupLoader(t *testing.T) {
	db := os.Getenv("GOWA_SETUP_TEST_DB")
	if db == "" {
		return
	}
	require.NoError(t, loadDoctorSettings())
	if os.Getenv("GOWA_SETUP_TEST_COMPOSE") == "1" {
		require.Equal(t, "0.0.0.0", config.AppHost)
		require.True(t, config.McpEnabled && config.McpOAuthEnabled)
		require.True(t, config.McpOAuthIssuerURL == setupIssuer)
		require.NoError(t, validateOAuthURLs())
		require.True(t, len(config.WhatsappWebhook) == 1 && config.WhatsappWebhook[0] == setupReceiver)
	} else {
		require.Equal(t, "127.0.0.1", config.AppHost)
	}
	require.Equal(t, "3000", config.AppPort)
	require.True(t, config.AppStaticsRequireAuth)
	require.Len(t, config.AppBasicAuthCredential, 1)
	password, ok := strings.CutPrefix(config.AppBasicAuthCredential[0], "admin:")
	require.True(t, ok)
	signingKey := config.WhatsappWebhookSecret
	require.True(t, password != signingKey)
	for _, value := range []string{password, signingKey} {
		decoded, err := hex.DecodeString(value)
		require.NoError(t, err)
		require.Len(t, decoded, 32)
	}
	want := "file:storages/whatsapp.db"
	if db == "postgres" {
		want = setupTestURI
	}
	require.True(t, config.DBURI == want)
	require.Empty(t, config.DBKeysURI)
	require.Empty(t, config.ChatStorageURI)
}

func TestSetupDestinationConflict(t *testing.T) {
	for _, name := range []string{".env", ".env.yaml", "storages", "statics", "compose.yaml", "docker-compose.yml", "compose.gowa.yaml", ".gowa-setup-interrupted"} {
		t.Run(name, func(t *testing.T) {
			dir := privateSetupDir(t)
			path := filepath.Join(dir, name)
			if name == "storages" || name == "statics" {
				require.NoError(t, os.Mkdir(path, 0700))
				path = filepath.Join(path, "existing")
			}
			require.NoError(t, os.WriteFile(path, []byte("CANARY"), 0600))
			for _, mode := range []string{"--dry-run", "--apply"} {
				out, e, rc := runCLI(t, dir, nil, "setup", "--json", mode)
				require.Equal(t, 1, rc)
				require.Contains(t, out, "SETUP_CONFLICT")
				require.Contains(t, out, "review_existing")
				require.NotContains(t, out+e, "CANARY")
				require.Equal(t, []string{name}, dirEntries(t, dir))
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, "CANARY", string(data))
			}
		})
	}
}

func TestSetupInheritedWebhooks(t *testing.T) {
	for _, tc := range []struct {
		key, value  string
		integration bool
	}{
		{"WHATSAPP_WEBHOOK", "https://old.example/CANARY", false},
		{"WHATSAPP_WEBHOOK_HEADERS", "Authorization: Bearer CANARY", false},
		{"WHATSAPP_WEBHOOK_HEADERS", "Authorization: Bearer CANARY", true},
	} {
		dir := privateSetupDir(t)
		env := []string{tc.key + "=" + tc.value}
		args := []string{"setup", "--json"}
		if tc.integration {
			args = append(args, "--integration=n8n")
			env = append(env, "GOWA_SETUP_WEBHOOK_URL=http://n8n:5678/new")
		}
		for _, flag := range []string{"--dry-run", "--apply"} {
			out, stderr, rc := runCLI(t, dir, env, append(args, flag)...)
			require.NotContains(t, out+stderr, "CANARY")
			require.Contains(t, out, "ENV_SHADOW")
			require.Contains(t, out, tc.key)
			if flag == "--apply" {
				require.Equal(t, 1, rc)
				require.Contains(t, out, "review_config")
			} else {
				require.Zero(t, rc)
			}
			require.Empty(t, dirEntries(t, dir))
		}
	}
}

func TestSetupSensitiveInput(t *testing.T) {
	dir := privateSetupDir(t)
	for _, uri := range []string{"", "CANARY", "file:CANARY", "postgres://db:invalid/CANARY", setupTestURI + "\nAPP_PORT=2", setupTestURI + "$HOME", setupTestURI + "'", setupTestURI + "#fragment"} {
		out, e, rc := runCLI(t, dir, []string{"GOWA_SETUP_DB_URI=" + uri}, "setup", "--json", "--database=postgres", "--apply")
		require.Equal(t, 1, rc)
		require.NotContains(t, out+e, "CANARY")
		require.Contains(t, out, "review_config")
		require.Contains(t, out, "GOWA_SETUP_DB_URI")
	}
	for _, key := range []string{"APP_BASIC_AUTH", "APP_HOST", "DB_URI", "DB_KEYS_URI", "MCP_OAUTH_DB_URI", "CHAT_STORAGE_URI", "WHATSAPP_WEBHOOK_SECRET"} {
		for _, mode := range []string{"--dry-run", "--apply"} {
			out, e, rc := runCLI(t, dir, []string{key + "=CANARY"}, "setup", "--json", mode)
			require.NotContains(t, out+e, "CANARY")
			require.Contains(t, out, key)
			if mode == "--apply" {
				require.Equal(t, 1, rc)
			} else {
				require.Zero(t, rc)
			}
		}
	}
	require.Empty(t, dirEntries(t, dir))
	out, e, rc := runCLI(t, dir, []string{"APP_HOST=127.0.0.1"}, "setup", "--json", "--apply")
	require.Zero(t, rc)
	require.Empty(t, e)
	require.Contains(t, out, "warning")
}

const (
	setupReceiver = "http://n8n:5678/webhook-test/CANARY?x=1&y=%23"
	setupIssuer   = "https://mcp.example.org:8443"
)

func TestSetupCompose(t *testing.T) {
	dir := privateSetupDir(t)
	args := []string{"setup", "--json", "--target=compose", "--integration=n8n", "--integration=mcp", "--database=postgres"}
	env := []string{"GOWA_SETUP_DB_URI=" + setupTestURI, "GOWA_SETUP_WEBHOOK_URL=" + setupReceiver, "GOWA_SETUP_MCP_ISSUER=" + setupIssuer}
	var original [][]byte
	for _, action := range []string{"create", "created", "unchanged"} {
		if action == "created" {
			args = append(args, "--apply")
		}
		out, e, rc := runCLI(t, dir, env, args...)
		require.Zero(t, rc)
		require.Empty(t, e)
		require.NotContains(t, out, "CANARY")
		var report cli.Report
		require.NoError(t, json.Unmarshal([]byte(out), &report))
		require.Equal(t, []cli.File{{Path: ".env", Action: action}, {Path: "compose.gowa.yaml", Action: action}}, report.Files)
		if action == "create" {
			require.Empty(t, dirEntries(t, dir))
			continue
		}
		require.Equal(t, []string{".env", "compose.gowa.yaml"}, dirEntries(t, dir))
		for i, f := range report.Files {
			path := filepath.Join(dir, f.Path)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			if action == "created" {
				original = append(original, data)
			} else {
				require.True(t, bytes.Equal(original[i], data))
			}
			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0600), info.Mode().Perm())
			}
		}
	}
	require.True(t, string(original[1]) == `services:
  gowa:
    image: ghcr.io/aldinokemal/go-whatsapp-web-multidevice:`+config.AppVersion+`
    env_file: .env
    ports:
      - "127.0.0.1:3000:3000"
    volumes:
      - ./storages:/app/storages
      - ./statics:/app/statics
`)
	helper := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSetupLoader$")
	helper.Dir = dir
	helper.Env = []string{"GOWA_SETUP_TEST_DB=postgres", "GOWA_SETUP_TEST_COMPOSE=1"}
	require.NoError(t, helper.Run())
	t.Run("compose loader", func(t *testing.T) {
		if exec.CommandContext(t.Context(), "docker", "compose", "version").Run() != nil {
			t.Skip("Docker Compose unavailable")
		}
		quiet := exec.CommandContext(t.Context(), "docker", "compose", "-f", "compose.gowa.yaml", "config", "--quiet")
		quiet.Dir = dir
		require.NoError(t, quiet.Run())
		cmd := exec.CommandContext(t.Context(), "docker", "compose", "-f", "compose.gowa.yaml", "config", "--format", "json")
		cmd.Dir = dir
		data, err := cmd.Output()
		require.NoError(t, err)
		var project struct {
			Services map[string]struct{ Environment map[string]string }
		}
		require.NoError(t, json.Unmarshal(data, &project))
		got := project.Services["gowa"].Environment
		require.True(t, len(got) == 10)
		for line := range strings.Lines(string(original[0])) {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if ok {
				require.True(t, got[k] == v)
			}
		}
	})
	path := filepath.Join(dir, "compose.gowa.yaml")
	for _, modified := range [][]byte{append(original[1], '#'), nil} {
		if modified == nil {
			require.NoError(t, os.Remove(path))
		} else {
			require.NoError(t, os.WriteFile(path, modified, 0600))
		}
		out, _, rc := runCLI(t, dir, env, args...)
		require.Equal(t, 1, rc)
		require.Contains(t, out, "SETUP_CONFLICT")
		after, err := os.ReadFile(filepath.Join(dir, ".env"))
		require.NoError(t, err)
		require.True(t, bytes.Equal(original[0], after))
	}
}

func TestSetupIntegrations(t *testing.T) {
	dir := privateSetupDir(t)
	for _, test := range []struct {
		recipe, key string
		invalid     []string
	}{
		{"mcp", "GOWA_SETUP_MCP_ISSUER", []string{"", "http://example.org", "https://CANARY@example.org", setupIssuer + "/path", setupIssuer + "?foo", setupIssuer + "#item", "https://:443", "https://example.org:80000"}},
		{"n8n", "GOWA_SETUP_WEBHOOK_URL", []string{"", "ftp://n8n", "http://:80", setupReceiver + ",https://other", setupReceiver + "\nAPP_PORT=1", setupReceiver + "$HOME", setupReceiver + "'"}},
	} {
		for _, value := range test.invalid {
			out, e, rc := runCLI(t, dir, []string{test.key + "=" + value}, "setup", "--json", "--apply", "--integration", test.recipe)
			require.Equal(t, 1, rc)
			require.Contains(t, out, test.key)
			require.NotContains(t, out+e, "CANARY")
			require.Empty(t, dirEntries(t, dir))
		}
	}
	for _, recipe := range []string{"n8n", "mcp", "CANARY", "n8n,mcp"} {
		out, e, rc := runCLI(t, dir, nil, "setup", "--json", "--apply", "--integration", recipe, "--integration", recipe)
		require.Equal(t, 2, rc)
		require.NotContains(t, out+e, "CANARY")
		require.Empty(t, dirEntries(t, dir))
	}
	for _, host := range []string{"localhost", "127.0.0.2", "[::1]", "n8n"} {
		out, _, rc := runCLI(t, dir, []string{"GOWA_SETUP_WEBHOOK_URL=http://" + host + ":5678/test"}, "setup", "--json", "--target=compose", "--integration=n8n")
		require.Zero(t, rc)
		require.Equal(t, host != "n8n", strings.Contains(out, "WEBHOOK_LOOPBACK"))
	}
	for _, override := range []string{"WHATSAPP_WEBHOOK", "MCP_ENABLED", "MCP_OAUTH_RESOURCE_URL", "APP_BASE_PATH"} {
		out, e, rc := runCLI(t, dir, []string{"GOWA_SETUP_WEBHOOK_URL=" + setupReceiver, "GOWA_SETUP_MCP_ISSUER=" + setupIssuer, override + "=CANARY"}, "setup", "--json", "--apply", "--integration=n8n", "--integration=mcp")
		require.Equal(t, 1, rc)
		require.Contains(t, out, override)
		require.NotContains(t, out+e, "CANARY")
		require.Empty(t, dirEntries(t, dir))
	}
}
