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
	"WEBHOOK_TEST_INVALID":    "Set GOWA_TEST_WEBHOOK_URL to one HTTP(S) URL without user info or fragments and GOWA_TEST_WEBHOOK_SECRET to a private test key.",
	"WEBHOOK_HTTP":            "Plain HTTP exposes the signed request. Use HTTPS outside an isolated test network.",
	"WEBHOOK_PREVIEW":         "No request sent. Use --send only with an isolated receiver.",
	"WEBHOOK_ACCEPTED":        "The receiver returned HTTP 2xx. Verify processing separately.",
	"WEBHOOK_REJECTED":        "Inspect the receiver's HTTP status and signature checks.",
	"WEBHOOK_UNREACHABLE":     "Check the receiver before retrying. A timeout can occur after processing.",
	"SETUP_READY":             "Apply only in an empty, private working directory.",
	"SETUP_CREATED":           "Retrieve the admin password and webhook key privately from .env.",
	"UNCHANGED":               "The existing project matches. Keep credentials in .env private.",
	"SETUP_CONFLICT":          "Review the existing project. For a new installation, use an empty private directory with mode 0700 on Unix.",
	"SETUP_PARTIAL":           "Inspect the project files before continuing. Preserve existing credentials.",
	"SETUP_IO":                "Check directory access and filesystem support for hard links.",
	"SETUP_INVALID":           "Check setup inputs and conflicting environment settings. Use GOWA_SETUP_DB_URI for PostgreSQL, GOWA_SETUP_WEBHOOK_URL for one n8n receiver and GOWA_SETUP_MCP_ISSUER for an HTTPS origin without a path.",
	"WEBHOOK_LOOPBACK":        "Loopback points to the GOWA container. Use the receiver's service hostname on a shared Docker network.",
	"ENV_SHADOW":              "This process setting takes precedence over local configuration.",
	"PRIVATE_DIRECTORY":       "Choose a private directory. Use mode 0700 on Unix or restrict the Windows ACL to your account, SYSTEM and Administrators.",
	"SQLITE_RETAINED":         "The existing SQLite file takes precedence over PostgreSQL sessions.",
	"STORE_PATH_UNREADABLE":   "Inspect the configured storage path and its parent directories.",
	"STORE_URI_INVALID":       "Check the storage URI scheme and connection settings.",
	"UPLOADS_UNVERIFIED":      "Normal startup must verify queued uploads against the selected database.",
	"POSTGRES_REACHABLE":      "The connection succeeded. Schema compatibility was not checked.",
	"POSTGRES_UNREACHABLE":    "Check PostgreSQL access, credentials and TLS settings.",
	"POSTGRES_NOT_CONFIGURED": "No selected store uses PostgreSQL.",
	"POSTGRES_TRACE_ENABLED":  "Unset PQGO_DEBUG before probing PostgreSQL to keep credentials out of driver logs.",
	"CONFIG_INVALID":          "Check .env syntax, access, bind address and configuration values.",
	"CONFIG_UNAVAILABLE":      "Dependent checks require valid settings.",
	"AUTH_REQUIRED":           "Set APP_BASIC_AUTH with a username and password for every account.",
	"AUTH_UNPROTECTED":        "Basic Auth is missing or incomplete. Protect the API with a global admin account before issuing Device API keys.",
	"SAMPLE_PASSWORD":         "Replace sample passwords before deployment.",
	"STATICS_PUBLIC":          "Enable APP_STATICS_REQUIRE_AUTH to protect downloaded files and allow Device API key issuance.",
	"OAUTH_URL_INVALID":       "Use HTTPS issuer and resource URLs with the same origin.",
	"WEBHOOK_URL_INVALID":     "Use HTTP or HTTPS webhook URLs.",
	"WEBHOOK_KEY_UNSTABLE":    "Set a private WHATSAPP_WEBHOOK_SECRET that survives restarts.",
	"MEDIA_CONFIG_INVALID":    "Check MEDIA_STORAGE and the required S3 settings.",
	"TOOL_MISSING":            "The optional executable was not found on PATH.",
	"REMOTE_UNVERIFIED":       "Offline checks do not verify remote access.",
	"CONVERSION_UNVERIFIED":   "No media conversion was attempted.",
	"INVALID_ARGUMENTS":       "Check the command options with --help.",
	"SERVER_AUTH_INVALID":     "Use one user:password in GOWA_CLI_AUTH or --local-auth with one APP_BASIC_AUTH account and a matching loopback port and base path.",
	"SERVER_UNAVAILABLE":      "Check the running server and network connectivity.",
	"HEALTH_PATH_MISSING":     "The proxy may not expose /health. Check the API result separately.",
	"API_AUTH_FAILED":         "Check the Basic Auth account. Device checks require credentials.",
	"API_INCOMPATIBLE":        "Check the server version, base path and proxy response.",
	"API_SKIPPED":             "A Device API key only checks the selected slot. Use an admin account to verify the global API.",
	"DEVICE_API_KEY_INVALID":  "Check GOWA_CLI_DEVICE_API_KEY for the current Device API key.",
	"DEVICE_ACCESS_DENIED":    "Check the slot ID and use its Device API key with whatsapp:read in GOWA_CLI_DEVICE_API_KEY.",
	"DEVICE_SKIPPED":          "Use --device to check a specific slot.",
	"DEVICE_NOT_FOUND":        "Check the slot name in the dashboard.",
	"DEVICE_NOT_READY":        "Check the selected slot in the dashboard.",
	"WORKDIR_UNAVAILABLE":     "Run the command from an accessible working directory.",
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
