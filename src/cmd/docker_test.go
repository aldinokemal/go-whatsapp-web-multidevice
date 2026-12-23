package cmd

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestDockerRestDispatch(t *testing.T) {
	for _, tc := range []struct {
		args []string
		rest bool
	}{
		{[]string{"rest"}, true},
		{[]string{"--port", "3000", "rest"}, true},
		{[]string{"--os", "doctor", "rest"}, true},
		{[]string{"--os", "rest", "doctor", "--json"}, false},
		{[]string{"--port", "3000", "doctor", "--json"}, false},
		{[]string{"--port=3000", "version"}, false},
		{[]string{"rest", "--help"}, false},
		{[]string{"rest", "--invalid=CANARY"}, false},
		{[]string{"help", "rest"}, false},
		{[]string{"setup", "--json"}, false},
	} {
		dir := t.TempDir()
		out, stderr, rc := runCLI(t, dir, nil, append([]string{"__docker-rest"}, tc.args...)...)
		require.Empty(t, out)
		require.Empty(t, stderr)
		require.Equal(t, tc.rest, rc == 0, tc.args)
		require.Empty(t, dirEntries(t, dir))
	}
}
