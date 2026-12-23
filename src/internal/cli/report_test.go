package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReport(t *testing.T) {
	for _, tc := range []struct {
		status string
		rc     int
	}{{"ok", 0}, {"warning", 0}, {"failed", 1}, {"usage_error", 2}, {"error", 3}} {
		require.Equal(t, tc.rc, ExitCode(Report{Status: tc.status}))
	}
	r := NewReport("doctor", "offline", "verify_server",
		Check{ID: "first", Code: "WORKDIR_OK", Status: "pass"},
		Check{ID: "second", Code: "OPTIONAL", Status: "skip", Hint: "CANARY"},
		Check{ID: "third", Code: "OPTIONAL", Status: "warn"})
	require.Equal(t, "warning", r.Status)
	r = NewReport("doctor", "offline", "verify_server", append(r.Checks,
		Check{ID: "fourth", Code: "WORKDIR_UNAVAILABLE", Status: "fail", Action: "inspect_files"},
		Check{ID: "last", Code: "OTHER", Status: "fail", Action: "stop"})...)
	require.Equal(t, "failed", r.Status)
	require.Equal(t, "inspect_files", r.NextAction)
	for _, machine := range []bool{false, true} {
		var b bytes.Buffer
		require.NoError(t, Write(&b, r, machine))
		require.NotContains(t, b.String(), "\x1b")
		require.NotContains(t, b.String(), "CANARY")
		require.Contains(t, b.String(), "WORKDIR_UNAVAILABLE")
		require.Contains(t, b.String(), "inspect_files")
		require.ErrorIs(t, Write(brokenWriter{}, r, machine), io.ErrClosedPipe)
		if machine {
			require.Equal(t, 1, bytes.Count(b.Bytes(), []byte("\n")))
			require.True(t, json.Valid(b.Bytes()))
			var wire struct {
				Checks []map[string]any `json:"checks"`
			}
			require.NoError(t, json.Unmarshal(b.Bytes(), &wire))
			for _, check := range wire.Checks {
				require.NotContains(t, check, "Action")
				require.NotContains(t, check, "action")
			}
			var decoded Report
			require.NoError(t, json.Unmarshal(append([]byte(`{"future":true,`), b.Bytes()[1:]...), &decoded))
			require.Equal(t, "first", decoded.Checks[0].ID)
			require.Equal(t, "last", decoded.Checks[4].ID)
			require.NotEmpty(t, decoded.Checks[3].Hint)
		}
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestReportRejectsUnknownAction(t *testing.T) {
	for _, machine := range []bool{true, false} {
		var b bytes.Buffer
		require.NoError(t, Write(&b, Report{NextAction: "CANARY", Status: "error"}, machine))
		require.NotContains(t, b.String(), "CANARY")
		require.Contains(t, b.String(), "stop")
	}
}
