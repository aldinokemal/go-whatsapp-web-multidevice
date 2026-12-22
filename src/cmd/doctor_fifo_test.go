//go:build linux || darwin

package cmd

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDoctorRejectsConfigPipe(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, ".env.yaml"), 0600))
	for _, args := range [][]string{nil, {"--server", "http://127.0.0.1:3000", "--local-auth"}} {
		out, stderr, rc := runCLI(t, dir, nil, append([]string{"doctor", "--json"}, args...)...)
		require.Equal(t, 1, rc)
		require.Empty(t, stderr)
		require.Contains(t, out, "review_config")
	}
}
