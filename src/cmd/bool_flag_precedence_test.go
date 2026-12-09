package cmd

import (
	"os"
	"os/exec"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// boolFlagPrecedenceCase is one environment/CLI combination and the value
// initEnvConfig must settle on. An empty env or flag leaves it unset.
type boolFlagPrecedenceCase struct {
	name, env, flag string
	want            bool
}

// fullBoolFlagPrecedenceCases covers defaults, env alone, CLI alone and an
// explicit CLI value overriding the environment.
var fullBoolFlagPrecedenceCases = []boolFlagPrecedenceCase{
	{"default disabled", "", "", false},
	{"environment enabled", "true", "", true},
	{"environment disabled", "false", "", false},
	{"CLI enabled without environment", "", "true", true},
	{"CLI disabled without environment", "", "false", false},
	{"explicit false overrides environment true", "true", "false", false},
	{"explicit true overrides environment false", "false", "true", true},
}

// boolFlagPrecedence checks that a boolean setting follows flag > env > default.
// Each case runs testName in a child process, since initEnvConfig changes Viper
// and other package globals; in the child, the test calls this again and it
// applies the case and asserts on target.
type boolFlagPrecedence struct {
	testName string // the calling test, run again in the child process
	flagName string // e.g. "chatwoot-message-status"
	envName  string // e.g. "CHATWOOT_MESSAGE_STATUS"
	target   *bool  // the config global initEnvConfig sets
}

const boolFlagHelperEnv = "GOWA_BOOL_FLAG_HELPER"

func (p boolFlagPrecedence) run(t *testing.T, cases []boolFlagPrecedenceCase) {
	t.Helper()
	if os.Getenv(boolFlagHelperEnv) == p.flagName {
		p.assertInChild(t)
		return
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^"+p.testName+"$")
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(),
				boolFlagHelperEnv+"="+p.flagName,
				p.envName+"="+tc.env,
				"GOWA_BOOL_FLAG_VALUE="+tc.flag,
				"GOWA_BOOL_FLAG_WANT="+strconv.FormatBool(tc.want))
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}

func (p boolFlagPrecedence) assertInChild(t *testing.T) {
	t.Helper()
	original := *p.target
	flag := rootCmd.PersistentFlags().Lookup(p.flagName)
	originalChanged := flag.Changed
	t.Cleanup(func() {
		*p.target = original
		flag.Changed = originalChanged
	})
	if value := os.Getenv("GOWA_BOOL_FLAG_VALUE"); value != "" {
		require.NoError(t, rootCmd.ParseFlags([]string{"--" + p.flagName + "=" + value}))
	}
	initEnvConfig()
	want, err := strconv.ParseBool(os.Getenv("GOWA_BOOL_FLAG_WANT"))
	require.NoError(t, err)
	require.Equal(t, want, *p.target)
}
