package cmd

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/doctor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDoctorStorageSelection(t *testing.T) {
	configureStorage(t, "postgres://user:CANARY@localhost/gowa")
	oldKeys, oldOAuth := config.DBKeysURI, config.McpOAuthDBURI
	t.Cleanup(func() { config.DBKeysURI, config.McpOAuthDBURI = oldKeys, oldOAuth })
	config.DBKeysURI, config.McpOAuthDBURI = "", ""
	check := func() map[string]cli.Check {
		result := map[string]cli.Check{}
		for _, c := range storageChecks(t.Context(), false, nil) {
			result[strings.TrimPrefix(c.ID, "storage.")] = c
		}
		return result
	}
	t.Run("missing SQLite files", func(t *testing.T) {
		configureStorage(t, "file:session.db")
		oldMCP, oldEnabled := config.McpEnabled, config.McpOAuthEnabled
		t.Cleanup(func() {
			config.McpEnabled, config.McpOAuthEnabled = oldMCP, oldEnabled
			config.DBKeysURI, config.McpOAuthDBURI = "", ""
		})
		for _, tc := range []struct{ options, code string }{
			{"?mode=rw", "STORE_PATH_UNREADABLE"},
			{"?mode=ro", "STORE_PATH_UNREADABLE"},
			{"?immutable=true", "STORE_PATH_UNREADABLE"},
			{"?mode=rwc", "STORE_SELECTED"},
			{"", "STORE_SELECTED"},
			{"?mode=memory", "STORE_SELECTED"},
		} {
			config.DBURI = "file:session.db" + tc.options
			config.DBKeysURI = "file:keys.db" + tc.options
			config.ChatStorageURI = "file:chat.db" + tc.options
			config.McpOAuthDBURI = "file:oauth.db" + tc.options
			config.McpEnabled, config.McpOAuthEnabled = true, true
			checks := check()
			for _, role := range []string{"session", "keys", "chat", "oauth"} {
				assert.Equal(t, tc.code, checks[role].Code, "%s%s", role, tc.options)
			}
			config.McpOAuthEnabled = false
			assert.Equal(t, "STORE_SELECTED", check()["oauth"].Code, tc.options)
			config.McpEnabled, config.McpOAuthEnabled = false, true
			assert.Equal(t, "STORE_SELECTED", check()["oauth"].Code, tc.options)
		}
		require.Empty(t, dirEntries(t, "."))
	})
	t.Run("directory at default or override", func(t *testing.T) {
		configureStorage(t, config.DBURI)
		t.Cleanup(func() { config.McpOAuthDBURI = "" })
		for _, path := range []string{"storages/chatstorage.db", "storages/oauth.db", "custom.db"} {
			require.NoError(t, os.MkdirAll(path, 0700))
		}
		for _, overridden := range []bool{false, true} {
			if overridden {
				config.ChatStorageURI = "file:custom.db?mode=rw"
				config.McpOAuthDBURI = "custom.db"
			}
			checks := check()
			for _, role := range []string{"chat", "oauth"} {
				assert.Equal(t, "sqlite", checks[role].Backend)
				assert.Equal(t, "fail", checks[role].Status)
				assert.Equal(t, "STORE_PATH_UNREADABLE", checks[role].Code)
			}
		}
	})
	for _, chat := range []bool{false, true} {
		for _, oauth := range []bool{false, true} {
			t.Run("defaults", func(t *testing.T) {
				configureStorage(t, config.DBURI)
				for role, present := range map[string]bool{"chatstorage": chat, "oauth": oauth} {
					if present {
						require.NoError(t, os.MkdirAll("storages", 0700))
						require.NoError(t, os.WriteFile("storages/"+role+".db", nil, 0600))
					}
				}
				checks := check()
				for role, present := range map[string]bool{"session": false, "keys": false, "chat": chat, "oauth": oauth} {
					if present {
						require.Equal(t, "SQLITE_RETAINED", checks[role].Code)
						require.Equal(t, "sqlite", checks[role].Backend)
					} else {
						require.Equal(t, "postgres", checks[role].Backend)
					}
				}
				if !chat && !oauth {
					require.Empty(t, dirEntries(t, "."))
				}
			})
		}
	}
	require.NoError(t, os.WriteFile("storages", nil, 0600))
	require.Equal(t, "STORE_PATH_UNREADABLE", check()["chat"].Code)
	_, err := chatStorageURI()
	require.Error(t, err)
	t.Chdir(t.TempDir())
	config.DBKeysURI = "file:keys.db"
	config.ChatStorageURI = "file:app.db"
	config.McpOAuthDBURI = "oauth.db"
	paths := []string{"app.db", "app.db-wal", "storages/blasts/job/upload", "storages/scheduled/job/upload"}
	modes := make(map[string]os.FileMode)
	for _, path := range paths {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte("fixture"), 0644))
		require.NoError(t, os.Chmod(path, 0644))
		info, err := os.Stat(path)
		require.NoError(t, err)
		modes[path] = info.Mode().Perm()
	}
	checks := check()
	for _, role := range []string{"keys", "chat", "oauth"} {
		require.Equal(t, "sqlite", checks[role].Backend)
		require.Equal(t, "pass", checks[role].Status)
	}
	require.Equal(t, "warn", checks["blasts"].Status)
	require.Equal(t, "warn", checks["scheduled"].Status)
	require.Equal(t, []string{"app.db", "app.db-wal", "storages"}, dirEntries(t, "."))
	for _, path := range paths {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, modes[path], info.Mode().Perm())
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "fixture", string(data))
	}
}

func TestDoctorSQLitePaths(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "store.db"), nil, 0600))
	check := func(t *testing.T, uri string) {
		t.Helper()
		out, stderr, rc := runCLI(t, dir, []string{"APP_HOST=127.0.0.1", "DB_URI=" + uri}, "doctor", "--json")
		require.Empty(t, stderr)
		require.Equal(t, 1, rc)
		require.Contains(t, out, "STORE_PATH_UNREADABLE")
	}
	for _, mode := range []string{"MEMORY", "bogus", "RW", "", "unknown&mode=rw", "ro&mode=rwc"} {
		t.Run("mode="+mode, func(t *testing.T) { check(t, "file:store.db?mode="+mode) })
	}
	check(t, "file://backup/store.db?mode=memory")
	check(t, "file:store.db?vfs=bogus")
	check(t, "file:store.db?cache=bogus")
	t.Run("dangling symlink", func(t *testing.T) {
		if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "storages")); err != nil {
			t.Skip("symlinks unavailable")
		}
		check(t, "file:storages/nested/store.db")
		check(t, "file:storages/store.db")
		require.NoDirExists(t, filepath.Join(dir, "missing"))
	})
}

func TestDoctorPostgresTrace(t *testing.T) {
	dir := t.TempDir()
	env := []string{"APP_HOST=127.0.0.1", "PQGO_DEBUG=1", "DB_URI=postgres://operator:CANARY@127.0.0.1:1/db?connect_timeout=1"}
	for _, args := range [][]string{{"doctor", "--json", "--check-postgres"}, {"doctor", "--check-postgres"}} {
		out, stderr, rc := runCLI(t, dir, env, args...)
		require.False(t, strings.Contains(out+stderr, "CANARY"), "sensitive probe output")
		require.Equal(t, 1, rc)
		require.Empty(t, stderr)
		require.Contains(t, out, "POSTGRES_TRACE_ENABLED")
	}
	out, stderr, rc := runCLI(t, dir, env, "doctor", "--json")
	require.Zero(t, rc)
	require.Empty(t, stderr)
	require.NotContains(t, out, "CANARY")
}

func TestDoctorPostgresOptIn(t *testing.T) {
	configureStorage(t, "postgres://localhost/gowa")
	calls := 0
	probe := func(context.Context, []doctor.Store) []cli.Check { calls++; return nil }
	storageChecks(t.Context(), false, probe)
	require.Zero(t, calls)
	config.ChatStorageURI = "postgres://user:CANARY@localhost:bad/db"
	storageChecks(t.Context(), true, probe)
	require.Zero(t, calls)
	config.ChatStorageURI = ""
	storageChecks(t.Context(), true, probe)
	require.Equal(t, 1, calls)
	for _, env := range []string{"DB_URI=file:test.db", "DB_URI=postgres://user:CANARY@localhost:bad/db", "DB_URI=bad://CANARY"} {
		out, e, rc := runCLI(t, t.TempDir(), []string{"APP_HOST=localhost", env}, "doctor", "--check-postgres", "--json")
		require.Equal(t, 1, rc)
		require.NotContains(t, out+e, "CANARY")
		require.Contains(t, out, `"mode":"postgres"`)
		if env == "DB_URI=file:test.db" {
			require.Contains(t, out, "POSTGRES_NOT_CONFIGURED")
		}
	}
}

func TestDoctorPostgresPreferStandby(t *testing.T) {
	// Keep a driver retry loop bounded by runCLI's subprocess timeout.
	for _, source := range []string{"dsn", "environment"} {
		t.Run(source, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			uri := "DB_URI=postgres://test@" + listener.Addr().String() + "/db"
			require.NoError(t, listener.Close())
			env := []string{"APP_HOST=localhost"}
			if source == "dsn" {
				uri += "?target_session_attrs=prefer-standby"
			} else {
				env = append(env, "PGTARGETSESSIONATTRS=prefer-standby")
			}
			out, _, rc := runCLI(t, t.TempDir(), append(env, uri), "doctor", "--check-postgres", "--json")
			require.Equal(t, 1, rc)
			require.Contains(t, out, "POSTGRES_UNREACHABLE")
		})
	}
}
