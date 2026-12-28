package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const cliHelperEnv = "GOWA_CLI_HELPER_PROCESS"

// TestCLIHelperProcess is not a real test: runCLI re-executes
// the test binary into it so the CLI runs in its own process, exactly as the
// real binary would, with its own stdout, stderr, exit code, and working dir.
func TestCLIHelperProcess(t *testing.T) {
	if os.Getenv(cliHelperEnv) != "1" {
		return
	}
	args := os.Args
	for i, arg := range args {
		if arg == "--" {
			args = args[i+1:]
			break
		}
	}
	os.Args = append([]string{"whatsapp"}, args...)
	Execute()
	os.Exit(0)
}

func runCLI(t *testing.T, dir string, env []string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestCLIHelperProcess$", "--"}, args...)...)
	cmd.Dir = dir
	// Race builds otherwise sleep for a second at every exit.
	cmd.Env = []string{cliHelperEnv + "=1", "GORACE=atexit_sleep_ms=0"}
	for _, key := range []string{"PATH", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR", "PATHEXT", "COMSPEC"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	require.NoError(t, ctx.Err())
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	} else {
		require.NoError(t, err)
	}
	return outBuf.String(), errBuf.String(), exitCode
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestLegacyCLI(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{nil, {"help"}, {"--help"}} {
		out, e, rc := runCLI(t, dir, nil, args...)
		require.Equal(t, 0, rc)
		require.Empty(t, e)
		for _, text := range []string{"Available Commands:", "rest", "version", "--debug"} {
			require.Contains(t, out, text)
		}
	}
	for _, args := range [][]string{{"rest", "--json"}, {"version", "--json"}, {"--json"}, {"missing"}} {
		out, e, rc := runCLI(t, dir, nil, args...)
		require.Equal(t, 1, rc)
		require.Empty(t, out)
		require.Contains(t, e, "Error: unknown")
	}
	require.Empty(t, dirEntries(t, dir))
}
