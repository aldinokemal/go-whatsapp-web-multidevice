// Package cli renders local command results. Use stable identifiers only,
// never error text, paths from configuration or remote response values.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
)

type Report struct {
	SchemaVersion int     `json:"schema_version"`
	Command       string  `json:"command"`
	CLIVersion    string  `json:"cli_version"`
	Mode          string  `json:"mode"`
	Status        string  `json:"status"`
	Checks        []Check `json:"checks"`
	Files         []File  `json:"files,omitempty"`
	NextAction    string  `json:"next_action"`
}

type Check struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Code    string `json:"code"`
	Hint    string `json:"hint,omitempty"`
	Backend string `json:"backend,omitempty"`
	Action  string `json:"-"` // Next action if this is the first failure.
}

type File struct {
	Path   string `json:"path"`
	Action string `json:"action"`
}

var hints = map[string]string{
	"INVALID_ARGUMENTS":   "Check the command options with --help.",
	"WORKDIR_UNAVAILABLE": "Run the command from an accessible working directory.",
}

func NewReport(command, mode, nextAction string, checks ...Check) Report {
	r := Report{SchemaVersion: 1, Command: command, CLIVersion: config.AppVersion, Mode: mode, Status: "ok", Checks: checks, NextAction: nextAction}
	for _, c := range checks {
		if c.Status == "fail" {
			r.Status = "failed"
			r.NextAction = c.Action
			if r.NextAction == "" {
				r.NextAction = "review_config"
			}
			break
		}
		if c.Status == "warn" {
			r.Status = "warning"
		}
	}
	return r
}

func ExitCode(report Report) int {
	switch report.Status {
	case "ok", "warning":
		return 0
	case "failed":
		return 1
	case "usage_error":
		return 2
	default:
		return 3
	}
}

func Write(w io.Writer, report Report, jsonMode bool) error {
	switch report.NextAction {
	case "apply_setup", "run_doctor", "verify_server", "select_device", "none",
		"review_config", "review_existing", "inspect_files", "inspect_server",
		"inspect_device", "inspect_receiver", "correct_arguments", "stop":
	default:
		report.NextAction = "stop"
	}
	report.Checks = append([]Check{}, report.Checks...)
	for i, c := range report.Checks {
		report.Checks[i].Hint = hints[c.Code]
	}
	if jsonMode {
		return json.NewEncoder(w).Encode(report)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s) %s\n", report.Command, report.Mode, report.Status)
	for _, c := range report.Checks {
		fmt.Fprintf(&b, "%s %s %s", c.Status, c.ID, c.Code)
		if c.Backend != "" {
			fmt.Fprintf(&b, " (%s)", c.Backend)
		}
		if c.Hint != "" {
			fmt.Fprintf(&b, " — %s", c.Hint)
		}
		b.WriteByte('\n')
	}
	for _, f := range report.Files {
		fmt.Fprintf(&b, "%s %s\n", f.Action, f.Path)
	}
	fmt.Fprintf(&b, "Next action %s\n", report.NextAction)
	_, err := io.WriteString(w, b.String())
	return err
}
