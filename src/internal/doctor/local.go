// Package doctor inspects the installation without starting GOWA.
package doctor

import (
	"net/netip"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
)

// Settings excludes credentials, URLs and the underlying validation errors.
type Settings struct {
	Host, Port                                                  string
	AuthAllowed, AuthComplete, SamplePassword, ProtectedStatics bool
	OAuthEnabled, OAuthValid                                    bool
	WebhookEnabled, WebhookValid, UnstableKey                   bool
	MediaValid                                                  bool
}

func CheckLocal(s Settings) []cli.Check {
	var checks []cli.Check
	check := func(id string, ok bool, pass, fail string) {
		c := cli.Check{ID: id, Status: "pass", Code: pass}
		if !ok {
			c.Status = "fail"
			c.Code = fail
		}
		checks = append(checks, c)
	}
	warn := func(id, code string) { checks = append(checks, cli.Check{ID: id, Status: "warn", Code: code}) }
	check("bind", validBind(s.Host, s.Port), "BIND_FORMAT_OK", "CONFIG_INVALID")
	check("auth", s.AuthAllowed, "AUTH_POLICY_OK", "AUTH_REQUIRED")
	if s.AuthAllowed && !s.AuthComplete {
		warn("authentication", "AUTH_UNPROTECTED")
	}
	if s.SamplePassword {
		warn("password", "SAMPLE_PASSWORD")
	}
	if !s.ProtectedStatics {
		warn("statics", "STATICS_PUBLIC")
	}
	if s.OAuthEnabled {
		check("oauth", s.OAuthValid, "OAUTH_URL_OK", "OAUTH_URL_INVALID")
	}
	if s.WebhookEnabled {
		check("webhook", s.WebhookValid, "WEBHOOK_URL_OK", "WEBHOOK_URL_INVALID")
		if s.UnstableKey {
			warn("webhook_secret", "WEBHOOK_KEY_UNSTABLE")
		}
	}
	check("media", s.MediaValid, "MEDIA_CONFIG_OK", "MEDIA_CONFIG_INVALID")
	for _, name := range []string{"ffmpeg", "cwebp", "dwebp", "webpmux"} {
		if _, err := exec.LookPath(name); err != nil {
			warn(name, "TOOL_MISSING")
		} else {
			checks = append(checks, cli.Check{ID: name, Status: "pass", Code: "TOOL_ON_PATH"})
		}
	}
	return append(checks,
		cli.Check{ID: "remote", Status: "skip", Code: "REMOTE_UNVERIFIED"},
		cli.Check{ID: "conversion", Status: "skip", Code: "CONVERSION_UNVERIFIED"},
	)
}

var hostnameLabel = regexp.MustCompile(`^[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?$`)

func validBind(host, port string) bool {
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return false
	}
	// REST concatenates host + ":" + port, so IPv6 must be bracketed.
	if host == "" {
		return true
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		_, err := netip.ParseAddr(host[1 : len(host)-1])
		return err == nil
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !hostnameLabel.MatchString(label) {
			return false
		}
	}
	return true
}
