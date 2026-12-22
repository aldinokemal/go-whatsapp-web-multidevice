package setup

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/stretchr/testify/require"
)

func TestSetupExistingPaths(t *testing.T) {
	for _, key := range []string{"APP_HOST", "APP_PORT", "APP_BASIC_AUTH", "APP_STATICS_REQUIRE_AUTH", "WHATSAPP_WEBHOOK_SECRET", "DB_URI", "DB_KEYS_URI", "CHAT_STORAGE_URI", "MCP_OAUTH_DB_URI"} {
		t.Setenv(key, "")
	}
	opts := Options{Target: "native", Database: "sqlite", Version: "v10.8.0"}
	dir := t.TempDir()
	_, err := Apply(dir, opts)
	require.NoError(t, err)
	path := filepath.Join(dir, ".env")
	original, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, test := range []string{"interrupted", "edited secret", "unsafe permissions", "symlink", "volume symlink", "directory symlink"} {
		t.Run(test, func(t *testing.T) {
			dest := t.TempDir()
			target := filepath.Join(dest, ".env")
			data := bytes.Clone(original)
			switch test {
			case "interrupted":
				data = data[:len(data)/2]
			case "edited secret":
				i := bytes.Index(data, []byte("admin:")) + len("admin:")
				if data[i] == '0' {
					data[i] = '1'
				} else {
					data[i] = '0'
				}
			case "symlink", "volume symlink", "directory symlink":
				if test == "volume symlink" {
					require.NoError(t, os.WriteFile(target, data, 0600))
					target = filepath.Join(dest, "storages")
				}
				src := path
				if test == "directory symlink" {
					src = dir
					dest = target
				}
				if err := os.Symlink(src, target); err != nil {
					t.Skip("symlinks unavailable")
				}
			}
			if test == "interrupted" || test == "edited secret" || test == "unsafe permissions" {
				require.NoError(t, os.WriteFile(target, data, 0600))
				if test == "unsafe permissions" {
					if runtime.GOOS == "windows" {
						t.Skip("use ACLs")
					}
					require.NoError(t, os.Chmod(target, 0644))
				}
			}
			_, err = Apply(dest, opts)
			require.ErrorIs(t, err, ErrConflict)
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.True(t, bytes.Equal(original, after))
		})
	}
}

func TestSetupCompetingWrite(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	path := filepath.Join(dir, ".env")
	require.NoError(t, os.WriteFile(path, []byte("winner"), 0600))
	files := []cli.File{{Path: ".env", Action: "create"}}
	err = publish(root, files, [][]byte{[]byte("loser")})
	require.ErrorIs(t, err, ErrConflict)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "winner", string(data))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}
