package cmd

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/stretchr/testify/require"
)

func TestDoctorConfigParity(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		env, flags []string
		code       string
	}{
		{"env", "APP_TIMEZONE=CANARY", []string{"APP_TIMEZONE=UTC"}, nil, "CONFIG_OK"},
		{"flags", "APP_TIMEZONE=CANARY", []string{"APP_TIMEZONE=CANARY2"}, []string{"--timezone=UTC"}, "CONFIG_OK"},
		{"clear", "APP_STATICS_REQUIRE_AUTH=true\nWHATSAPP_WEBHOOK=CANARY", nil, []string{"--statics-require-auth=false", "--webhook="}, "CONFIG_OK"},
		{"timezone", "APP_TIMEZONE=CANARY", nil, nil, "CONFIG_INVALID"},
		{"duration", "APP_UI_UPDATE_INTERVAL=CANARY", nil, nil, "CONFIG_INVALID"},
		{"headers", "WHATSAPP_WEBHOOK_HEADERS=CANARY", nil, nil, "CONFIG_INVALID"},
		{"pacing", "WHATSAPP_SEND_PACING_DAILY_LIMITS=CANARY", nil, nil, "CONFIG_INVALID"},
		{"media", "MEDIA_STORAGE=s3\nS3_SECRET_ACCESS_KEY=CANARY", nil, nil, "MEDIA_CONFIG_INVALID"},
		{"statics", "APP_STATICS_REQUIRE_AUTH=true", nil, nil, "AUTH_REQUIRED"},
		{"oauth", "MCP_ENABLED=true\nMCP_OAUTH_ENABLED=true\nAPP_BASIC_AUTH=u:CANARY\nMCP_OAUTH_ISSUER_URL=https://a.example\nMCP_OAUTH_RESOURCE_URL=https://b.example/mcp", nil, nil, "OAUTH_URL_INVALID"},
		{"webhook", "WHATSAPP_WEBHOOK=CANARY", nil, nil, "WEBHOOK_URL_INVALID"},
		{"webhook space", "WHATSAPP_WEBHOOK=http://one, http://two/CANARY", nil, nil, "WEBHOOK_URL_INVALID"},
		{"quoted webhook comma", "", nil, []string{`--webhook="https://one.example/hook?events=CANARY,receipt"`}, "WEBHOOK_URL_OK"},
		{"unquoted webhook comma", "", nil, []string{"--webhook=https://one.example/hook?events=CANARY,receipt"}, "WEBHOOK_URL_INVALID"},
		{"empty webhook entry", "WHATSAPP_WEBHOOK=https://one.example,", nil, nil, "WEBHOOK_URL_INVALID"},
		{"empty webhook list entries", "WHATSAPP_WEBHOOK=,", nil, nil, "WEBHOOK_URL_INVALID"},
		{"webhook with no host", "WHATSAPP_WEBHOOK=http://:8080/hook", nil, nil, "WEBHOOK_URL_INVALID"},
		{"docker webhook", "WHATSAPP_WEBHOOK=http://n8n:5678/hook,http://receiver", nil, nil, "CONFIG_OK"},
		{"local incomplete", "APP_BASIC_AUTH=admin:", nil, nil, "AUTH_UNPROTECTED"},
		{"insecure", "APP_HOST=0.0.0.0\nAPP_ALLOW_UNAUTHENTICATED=true", nil, nil, "AUTH_UNPROTECTED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_HOST=127.0.0.1\n"+tc.file+"\n"), 0600))
			stdout, stderr, rc := runCLI(t, dir, tc.env, append([]string{"doctor", "--json"}, tc.flags...)...)
			require.NotContains(t, stdout+stderr, "CANARY")
			require.Empty(t, stderr)
			var report cli.Report
			require.NoError(t, json.Unmarshal([]byte(stdout), &report))
			require.Contains(t, stdout, tc.code)
			if tc.code == "CONFIG_OK" || tc.code == "AUTH_UNPROTECTED" || tc.code == "WEBHOOK_URL_OK" {
				require.Zero(t, rc)
			} else {
				require.Equal(t, 1, rc)
				require.Equal(t, "review_config", report.NextAction)
			}
		})
	}
}

func TestDoctorNoStartup(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "storages", "scheduled", "pending"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "storages", "scheduled", "pending", "upload"), []byte("CANARY"), 0600))
	type entry struct {
		mode fs.FileMode
		data string
	}
	snapshot := func() map[string]entry {
		files := map[string]entry{}
		require.NoError(t, filepath.Walk(dir, func(path string, info fs.FileInfo, err error) error {
			if err != nil {
				return err
			}
			var data []byte
			if !info.IsDir() {
				data, err = os.ReadFile(path)
			}
			files[path] = entry{info.Mode(), string(data)}
			return err
		}))
		return files
	}
	for _, tc := range []struct {
		file     string
		wantExit int
	}{
		{"APP_HOST=127.0.0.1\n", 0},
		{"APP_BASIC_AUTH=\"CANARY\n", 1},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte(tc.file), 0600))
		before := snapshot()
		stdout, stderr, rc := runCLI(t, dir, nil, "doctor", "--json")
		after := snapshot()
		require.Equal(t, before, after)
		require.NotContains(t, stdout+stderr, "CANARY")
		require.Equal(t, tc.wantExit, rc)
		if tc.wantExit == 1 {
			require.Contains(t, stdout, "CONFIG_INVALID")
			require.Contains(t, stdout, "CONFIG_UNAVAILABLE")
		}
	}
}

func TestDoctorConfigFile(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr, rc := runCLI(t, dir, []string{"APP_HOST=localhost"}, "doctor", "--json")
	require.Zero(t, rc)
	require.Empty(t, stderr)
	require.Contains(t, stdout, "CONFIG_OK")

	require.NoError(t, os.Mkdir(filepath.Join(dir, ".env"), 0700))
	stdout, stderr, rc = runCLI(t, dir, []string{"APP_HOST=localhost"}, "doctor", "--json")
	require.Equal(t, 1, rc)
	require.Empty(t, stderr)
	require.Contains(t, stdout, "CONFIG_INVALID")
}

func TestDoctorConfigFilePrecedence(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_TIMEZONE=invalid"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.yaml"), []byte("APP_HOST=127.0.0.1"), 0600))
	out, e, rc := runCLI(t, dir, nil, "doctor", "--json")
	require.Zero(t, rc, e)
	require.Contains(t, out, "CONFIG_OK")
}
