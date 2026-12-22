package cmd

import (
	"context"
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
	for _, path := range paths {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte("fixture"), 0644))
		require.NoError(t, os.Chmod(path, 0644))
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
		require.Equal(t, os.FileMode(0644), info.Mode().Perm())
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "fixture", string(data))
	}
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
