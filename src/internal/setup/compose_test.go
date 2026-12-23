package setup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/stretchr/testify/require"
)

func TestSetupPartialPublish(t *testing.T) {
	dir := privateSetupDir(t)
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	path := filepath.Join(dir, "compose.gowa.yaml")
	require.NoError(t, os.WriteFile(path, []byte("winner"), 0600))
	files := []cli.File{{Path: ".env", Action: "create"}, {Path: "compose.gowa.yaml", Action: "create"}}
	err = publish(root, files, [][]byte{[]byte("original"), []byte("loser")})
	require.ErrorIs(t, err, ErrPartial)
	require.Equal(t, "created", files[0].Action)
	require.Equal(t, "conflict", files[1].Action)
	for name, want := range map[string]string{".env": "original", "compose.gowa.yaml": "winner"} {
		data, err := root.ReadFile(name)
		require.NoError(t, err)
		require.Equal(t, want, string(data))
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 2)
}

func TestSetupComposeTag(t *testing.T) {
	for _, version := range []string{"", "latest", "1.2.3", "v1.2.3-dev", "v1.2.3\n    command: whoami", "v01.2.3"} {
		_, err := Preview(privateSetupDir(t), Options{Target: "compose", Database: "sqlite", Version: version})
		require.ErrorIs(t, err, ErrInput)
	}
}
