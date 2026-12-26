package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/store/sqlstore"
)

func TestDoctorDeviceAPICredentials(t *testing.T) {
	const key = "gowa_dev_CANARYabcdefghijklmnopqrstuvwxyz1234567890A"
	dir := t.TempDir()
	for _, tc := range []struct {
		admin        bool
		status, exit int
		code         string
	}{
		{false, 200, 0, "DEVICE_READY"},
		{true, 200, 0, "DEVICE_READY"},
		{true, 401, 1, "DEVICE_API_KEY_INVALID"},
		{true, 403, 1, "DEVICE_ACCESS_DENIED"},
		{true, 302, 1, "API_INCOMPATIBLE"},
	} {
		var requests []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.RequestURI)
			switch r.RequestURI {
			case "/health":
				if r.Header.Get("Authorization") != "" {
					t.Error("credential sent to public /health")
				}
				fmt.Fprint(w, "OK")
			case "/gowa/app/info":
				if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != "CANARY" {
					t.Error("global API received wrong credentials")
				}
				fmt.Fprint(w, `{"code":"SUCCESS","results":{"version":"v10.8.0"}}`)
			case "/gowa/devices/support/status":
				if r.Header.Get("Authorization") != "Bearer "+key {
					t.Error("device API received wrong credentials")
				}
				w.Header().Set("Location", "/untrusted")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, `{"code":"SUCCESS","results":{"device_id":"support","is_logged_in":true,"is_connected":true}}`)
			default:
				t.Error("unexpected request")
			}
		}))
		env := []string{"GOWA_CLI_DEVICE_API_KEY=" + key}
		paths := []string{"/health"}
		if tc.admin {
			env = append(env, "GOWA_CLI_AUTH=admin:CANARY")
			paths = append(paths, "/gowa/app/info")
		}
		result := cliResult(t, dir, env, tc.exit, "doctor", "--json", "--server", server.URL+"/gowa", "--device", "support")
		server.Close()
		require.Equal(t, append(paths, "/gowa/devices/support/status"), requests)
		require.Len(t, result.Checks, 3)
		if !tc.admin {
			require.Equal(t, "API_SKIPPED", result.Checks[1].Code)
		}
		require.Equal(t, tc.code, result.Checks[2].Code)
	}
}

func TestDoctorServerContract(t *testing.T) {
	oldAuth, oldUI, oldBase := config.AppBasicAuthCredential, config.AppUIEnabled, config.AppBasePath
	oldMCP, oldOAuth, oldURI := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	t.Cleanup(func() {
		config.AppBasicAuthCredential, config.AppUIEnabled, config.AppBasePath = oldAuth, oldUI, oldBase
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = oldMCP, oldOAuth, oldURI
	})
	config.AppBasicAuthCredential, config.AppUIEnabled, config.AppBasePath = []string{"operator:CANARY"}, false, "/gowa"
	config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = true, false, "file:"+filepath.Join(t.TempDir(), "oauth.db")
	// Health only checks that a session store is attached. Never open it.
	dm := whatsapp.NewDeviceManager(&sqlstore.Container{}, nil, nil)
	const slot = "Sales Team+100%CANARY"
	require.NoError(t, dm.AddDevice(whatsapp.NewDeviceInstance(slot, nil, nil)))
	require.NoError(t, dm.AddDevice(whatsapp.NewDeviceInstance("support/eu", nil, nil)))
	session := usecase.NewAppService(dm, nil)
	svc := services{dm: dm, Device: usecase.NewDeviceService(dm, session, nil)}
	svc.App = session
	app, err := buildApp(t.Context(), svc)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := app.Test(r)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	defer server.Close()

	dir := t.TempDir()
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	env := "APP_BASIC_AUTH=operator:CANARY\nAPP_PORT=" + u.Port() + "\nAPP_BASE_PATH=/gowa\nMEDIA_STORAGE=invalid\nAPP_TIMEZONE=invalid\nGOWA_CLI_AUTH=ignored:ignored\n"
	env += "GOWA_CLI_DEVICE_API_KEY=ignored-CANARY\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0600))
	for _, tc := range []struct {
		args, env    []string
		exit         int
		code, action string
	}{
		{[]string{"--local-auth", "--device", slot}, nil, 1, "DEVICE_NOT_READY", "inspect_device"},
		{[]string{"--device", "missing"}, []string{"GOWA_CLI_AUTH=operator:CANARY"}, 1, "DEVICE_NOT_FOUND", "inspect_device"},
		{nil, nil, 1, "API_AUTH_FAILED", "inspect_server"},
		{[]string{"--local-auth"}, nil, 0, "DEVICE_SKIPPED", "select_device"},
		{[]string{"--local-auth", "--port", u.Port(), "--base-path", "/gowa"}, []string{"APP_PORT=1", "APP_BASE_PATH=/wrong"}, 0, "DEVICE_SKIPPED", "select_device"},
		{[]string{"--local-auth"}, []string{"APP_HOST=127.0.0.1", "APP_PORT=0" + u.Port()}, 0, "DEVICE_SKIPPED", "select_device"},
		{[]string{"--local-auth", "--host", "127.0.0.1"}, []string{"APP_HOST=[::1]"}, 0, "DEVICE_SKIPPED", "select_device"},
		{[]string{"--local-auth", "--device", "support/eu"}, nil, 1, "DEVICE_NOT_READY", "inspect_device"},
	} {
		args := append([]string{"doctor", "--json", "--server", server.URL + "/gowa/"}, tc.args...)
		out, stderr, rc := runCLI(t, dir, tc.env, args...)
		require.Empty(t, stderr)
		require.NotContains(t, out, "CANARY")
		require.NotContains(t, out, server.URL)
		require.Equal(t, tc.exit, rc, out)
		var report cli.Report
		require.NoError(t, json.Unmarshal([]byte(out), &report))
		require.Equal(t, "server", report.Mode)
		require.Equal(t, "HEALTH_OK", report.Checks[0].Code)
		require.Equal(t, tc.code, report.Checks[len(report.Checks)-1].Code)
		require.Equal(t, tc.action, report.NextAction)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_BASIC_AUTH=\"CANARY"), 0600))
	out, stderr, rc := runCLI(t, dir, []string{"GOWA_CLI_AUTH=operator:CANARY"}, "doctor", "--json", "--server", server.URL+"/gowa")
	require.Empty(t, stderr)
	require.NotContains(t, out, "CANARY")
	require.Zero(t, rc, out)
	require.Contains(t, out, "API_OK")
	require.Equal(t, []string{".env"}, dirEntries(t, dir))
}

func TestDoctorAuthBoundary(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
	}))
	defer server.Close()
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	dir := t.TempDir()
	env := "APP_BASIC_AUTH=user:CANARY\nAPP_PORT=" + u.Port() + "\nAPP_BASE_PATH=/gowa\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0600))
	base := server.URL + "/gowa"
	for _, tc := range []struct {
		args, env []string
		exit      int
	}{
		{[]string{"--local-auth"}, nil, 2},
		{[]string{"--device", "CANARY"}, nil, 2},
		{[]string{"--server="}, nil, 2},
		{[]string{"--server", base, "--device="}, nil, 2},
		{[]string{"--server", base, "--device", "../CANARY"}, nil, 2},
		{[]string{"--server", base, "--basic-auth=user:CANARY"}, nil, 2},
		{[]string{"--server", base, "--bad=CANARY"}, nil, 2},
		{[]string{"--server", base, "--timeout=CANARY"}, nil, 2},
		{[]string{"--server", base, "--timeout", "31s"}, nil, 2},
		{[]string{"--server", base, "--timeout", "0s"}, nil, 2},
		{[]string{"--server", base, "--check-postgres"}, nil, 2},
		{[]string{"--server", base, "--local-auth"}, []string{"GOWA_CLI_AUTH=user:CANARY"}, 2},
		{[]string{"--server", base}, []string{"GOWA_CLI_AUTH=CANARY"}, 1},
		{[]string{"--server", base, "--device", "support"}, []string{"GOWA_CLI_DEVICE_API_KEY=gowa_dev_CANARY\ninvalid"}, 1},
		{[]string{"--server", base, "--local-auth"}, []string{"APP_BASIC_AUTH=admin:CANARY,other:CANARY"}, 1},
		{[]string{"--server", base, "--local-auth"}, []string{"APP_BASIC_AUTH=admin:"}, 1},
		{[]string{"--server", base, "--local-auth"}, []string{"APP_PORT=1"}, 1},
		{[]string{"--server", base, "--local-auth"}, []string{"APP_HOST=[::1]"}, 1},
		{[]string{"--server", base, "--local-auth"}, []string{"APP_HOST=127.0.0.2"}, 1},
		{[]string{"--server", base, "--local-auth", "--host", "10.1.1.1"}, []string{"APP_HOST=127.0.0.1"}, 1},
		{[]string{"--server", server.URL, "--local-auth"}, nil, 1},
		{[]string{"--server", "https://example.invalid/gowa", "--local-auth"}, nil, 1},
	} {
		out, stderr, rc := runCLI(t, dir, tc.env, append([]string{"doctor", "--json"}, tc.args...)...)
		require.Empty(t, stderr)
		require.NotContains(t, out, "CANARY")
		require.True(t, json.Valid([]byte(out)))
		require.Equal(t, tc.exit, rc, out)
		require.Zero(t, calls.Load())
	}
}
