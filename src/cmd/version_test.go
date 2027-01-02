package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runVersionHelper(t *testing.T, dir string, env []string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	return runCLI(t, dir, env, args...)
}

func TestVersionCommand(t *testing.T) {
	want := strings.TrimPrefix(config.AppVersion, "v")
	require.NotEmpty(t, want)
	require.False(t, strings.HasPrefix(want, "v"))

	tests := []struct {
		name    string
		args    []string
		env     []string
		dotEnv  string
		wantOut string
		wantErr string
		wantRC  int
	}{
		{
			name:    "prints only the version",
			args:    []string{"version"},
			wantOut: want + "\n",
		},
		{
			name:    "accepts global flags without side effects",
			args:    []string{"--debug=true", "version", "--port=9999", "--db-uri=file:storages/flag.db"},
			wantOut: want + "\n",
		},
		{
			name: "ignores .env and environment configuration",
			args: []string{"version"},
			env: []string{
				"APP_DEBUG=true",
				"APP_PORT=4321",
				"WHATSAPP_WEBHOOK_SECRET=env-secret-should-not-print",
			},
			dotEnv:  "APP_DEBUG=true\nWHATSAPP_WEBHOOK_SECRET=dotenv-secret-should-not-print\n",
			wantOut: want + "\n",
		},
		{
			name:    "rejects positional arguments",
			args:    []string{"version", "extra"},
			wantErr: `unknown command "extra"`,
			wantRC:  1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			wantEntries := []string{}
			if tt.dotEnv != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte(tt.dotEnv), 0o600))
				wantEntries = append(wantEntries, ".env")
			}

			stdout, stderr, rc := runVersionHelper(t, dir, tt.env, tt.args...)

			assert.Equal(t, tt.wantRC, rc, "stderr: %s", stderr)
			if tt.wantErr == "" {
				assert.Equal(t, tt.wantOut, stdout)
				assert.Empty(t, stderr)
			} else {
				assert.Empty(t, stdout)
				assert.Contains(t, stderr, tt.wantErr)
			}
			// initApp would create storages/ and statics/ here.
			assert.ElementsMatch(t, wantEntries, dirEntries(t, dir))
		})
	}
}
