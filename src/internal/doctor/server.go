package doctor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
)

type ServerTarget struct {
	BaseURL, DeviceID, Credential, DeviceAPIKey string `json:"-"`
}

func loopback(u *url.URL) bool {
	ip, err := netip.ParseAddr(u.Hostname())
	return err == nil && ip.Zone() == "" && ip.IsLoopback()
}

func targetPort(u *url.URL) string {
	if u.Port() != "" {
		return u.Port()
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func (t ServerTarget) Valid() bool {
	u, err := url.Parse(t.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(t.BaseURL, "?#") ||
		strings.HasSuffix(u.Host, ":") || !validBind(strings.TrimSuffix(u.Host, ":"+u.Port()), targetPort(u)) ||
		(u.Scheme != "https" && !(u.Scheme == "http" && loopback(u))) {
		return false
	}
	// Require a canonical prefix. Reject encoded separators, nested escapes
	// and paths a proxy might normalize to a different endpoint.
	prefix := strings.TrimSuffix(u.Path, "/")
	if u.RawPath != "" || strings.ContainsAny(prefix, `\%?#`) || strings.IndexFunc(prefix, unicode.IsControl) >= 0 ||
		!utf8.ValidString(prefix) || (prefix != "" && path.Clean(prefix) != prefix) || strings.Contains(u.Path, "//") {
		return false
	}
	id := t.DeviceID
	if id == "" {
		return true
	}
	// Slashes in registered aliases are escaped as part of a single segment.
	// Do not allow a proxy decoding them to introduce a traversal segment.
	for segment := range strings.SplitSeq(id, "/") {
		if segment == "." || segment == ".." || segment == "" {
			return false
		}
	}
	return strings.TrimSpace(id) != "" && !strings.Contains(id, `\`) &&
		utf8.ValidString(id) && strings.IndexFunc(id, unicode.IsControl) < 0
}

func (t ServerTarget) MatchesLocal(host, port, basePath string) bool {
	u, err := url.Parse(t.BaseURL)
	if err != nil || !loopback(u) || !validBind(host, port) || strings.TrimSuffix(u.Path, "/") != strings.TrimSuffix(basePath, "/") {
		return false
	}
	want, _ := strconv.ParseUint(port, 10, 16)
	got, portErr := strconv.ParseUint(targetPort(u), 10, 16)
	if portErr != nil || got != want {
		return false
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if strings.EqualFold(host, "localhost") {
		return ip == netip.MustParseAddr("127.0.0.1")
	}
	if host == "" {
		return true
	}
	bind, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
	return err == nil && (bind == ip || (bind.IsUnspecified() && bind.Is4() == ip.Is4()))
}

var serverVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

// Device API keys contain 32 random bytes encoded as unpadded base64url.
var deviceAPIKey = regexp.MustCompile(`^gowa_dev_[A-Za-z0-9_-]{43}$`)

// CheckServer shares the caller's deadline across the three read-only probes.
func CheckServer(ctx context.Context, client *http.Client, target ServerTarget) []cli.Check {
	if !target.Valid() {
		return []cli.Check{{ID: "arguments", Status: "fail", Code: "INVALID_ARGUMENTS", Action: "correct_arguments"}}
	}
	var basic string
	if target.Credential != "" {
		user, password, _ := strings.Cut(target.Credential, ":")
		if user == "" || password == "" || strings.Contains(target.Credential, ",") || strings.IndexFunc(target.Credential, unicode.IsControl) >= 0 {
			return []cli.Check{{ID: "auth", Status: "fail", Code: "SERVER_AUTH_INVALID"}}
		}
		basic = "Basic " + base64.StdEncoding.EncodeToString([]byte(target.Credential))
	}
	if target.DeviceAPIKey != "" && !deviceAPIKey.MatchString(target.DeviceAPIKey) {
		return []cli.Check{{ID: "auth", Status: "fail", Code: "DEVICE_API_KEY_INVALID"}}
	}
	u, _ := url.Parse(target.BaseURL)
	origin := u.Scheme + "://" + u.Host
	base := origin + strings.TrimSuffix(u.EscapedPath(), "/")
	probe := *client
	probe.Jar = nil
	probe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if loopback(u) {
		transport := probe.Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		if tr, ok := transport.(*http.Transport); ok {
			direct := tr.Clone()
			direct.Proxy = nil
			probe.Transport = direct
			defer direct.CloseIdleConnections()
		}
	}

	var checks []cli.Check
	fail := func(id, code string) []cli.Check {
		action := "inspect_server"
		if strings.HasPrefix(code, "DEVICE_") {
			action = "inspect_device"
		}
		return append(checks, cli.Check{ID: id, Status: "fail", Code: code, Action: action})
	}
	status, body, failure := probeGET(ctx, &probe, origin+"/health", "")
	switch {
	case failure != "":
		return fail("health", failure)
	case status == http.StatusNotFound:
		checks = append(checks, cli.Check{ID: "health", Status: "warn", Code: "HEALTH_PATH_MISSING"})
	case status == http.StatusOK && strings.TrimSpace(string(body)) == "OK":
		checks = append(checks, cli.Check{ID: "health", Status: "pass", Code: "HEALTH_OK"})
	default:
		return fail("health", "API_INCOMPATIBLE")
	}

	// A device-only operator has no access to the global API. Never send
	// the device key to /app/info or retry the slot probe as an administrator.
	if target.DeviceAPIKey != "" && basic == "" {
		checks = append(checks, cli.Check{ID: "api", Status: "skip", Code: "API_SKIPPED"})
	} else {
		status, body, failure = probeGET(ctx, &probe, base+"/app/info", basic)
		if failure != "" {
			return fail("api", failure)
		}
		var info struct {
			Code    string
			Results struct{ Version string }
		}
		if status != http.StatusOK || json.Unmarshal(body, &info) != nil || info.Code != "SUCCESS" || !serverVersion.MatchString(info.Results.Version) {
			return fail("api", "API_INCOMPATIBLE")
		}
		checks = append(checks, cli.Check{ID: "api", Status: "pass", Code: "API_OK"})
	}
	if target.DeviceID == "" {
		return append(checks, cli.Check{ID: "device", Status: "skip", Code: "DEVICE_SKIPPED"})
	}
	authorization := basic
	if target.DeviceAPIKey != "" {
		authorization = "Bearer " + target.DeviceAPIKey
	}
	if authorization == "" {
		return fail("device", "API_AUTH_FAILED")
	}

	slot := strings.ReplaceAll(url.PathEscape(target.DeviceID), "+", "%2B")
	status, body, failure = probeGET(ctx, &probe, base+"/devices/"+slot+"/status", authorization)
	if status == http.StatusForbidden {
		return fail("device", "DEVICE_ACCESS_DENIED")
	}
	if status == http.StatusUnauthorized && target.DeviceAPIKey != "" {
		return fail("device", "DEVICE_API_KEY_INVALID")
	}
	if failure != "" {
		return fail("device", failure)
	}
	var device struct {
		Code    string
		Results struct {
			ID        string `json:"device_id"`
			Connected *bool  `json:"is_connected"`
			LoggedIn  *bool  `json:"is_logged_in"`
		}
	}
	if json.Unmarshal(body, &device) != nil {
		return fail("device", "API_INCOMPATIBLE")
	}
	if status == http.StatusNotFound && device.Code == "NOT_FOUND" {
		return fail("device", "DEVICE_NOT_FOUND")
	}
	d := device.Results
	if status != http.StatusOK || device.Code != "SUCCESS" || d.ID != target.DeviceID || d.Connected == nil || d.LoggedIn == nil {
		return fail("device", "API_INCOMPATIBLE")
	}
	if !*d.Connected || !*d.LoggedIn {
		return fail("device", "DEVICE_NOT_READY")
	}
	return append(checks, cli.Check{ID: "device", Status: "pass", Code: "DEVICE_READY"})
}

func probeGET(ctx context.Context, client *http.Client, endpoint, authorization string) (int, []byte, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, nil, "API_INCOMPATIBLE"
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, "SERVER_UNAVAILABLE"
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return res.StatusCode, nil, "API_AUTH_FAILED"
	case http.StatusServiceUnavailable:
		return 0, nil, "SERVER_UNAVAILABLE"
	case http.StatusNotFound:
		// The proxy's root error page says nothing about the prefixed API.
		if req.URL.Path == "/health" {
			return res.StatusCode, nil, ""
		}
	case http.StatusOK:
	default:
		return 0, nil, "API_INCOMPATIBLE"
	}
	const limit = 64 << 10
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return 0, nil, "SERVER_UNAVAILABLE"
	}
	if len(body) > limit {
		return 0, nil, "API_INCOMPATIBLE"
	}
	return res.StatusCode, body, ""
}
