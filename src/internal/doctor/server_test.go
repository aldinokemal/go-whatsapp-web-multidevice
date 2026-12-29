package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const apiOK = `{"code":"SUCCESS","results":{"version":"v10.8.0"}}`

func TestDoctorProbePaths(t *testing.T) {
	for slot, path := range map[string]string{"Sales Team": "Sales%20Team", "A+B": "A%2BB", "AB%2B": "AB%252B", "support/eu": "support%2Feu"} {
		var requests []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.RequestURI)
			if r.URL.Path == "/health" {
				if r.Header.Get("Authorization") != "" {
					t.Error("credential on public health check")
				}
				fmt.Fprint(w, "OK")
				return
			}
			if u, p, ok := r.BasicAuth(); !ok || u != "operator" || p != "CANARY:1" {
				t.Error("missing API credential")
			}
			if r.URL.Path == "/gowa/app/info" {
				fmt.Fprint(w, apiOK)
				return
			}
			fmt.Fprintf(w, `{"code":"SUCCESS","results":{"device_id":%q,"is_connected":false,"is_logged_in":true}}`, slot)
		}))
		checks := CheckServer(t.Context(), server.Client(), ServerTarget{BaseURL: server.URL + "/gowa/", DeviceID: slot, Credential: "operator:CANARY:1"})
		server.Close()
		require.Equal(t, []string{"GET /health", "GET /gowa/app/info", "GET /gowa/devices/" + path + "/status"}, requests)
		require.Equal(t, "DEVICE_NOT_READY", checks[2].Code)
	}
}

func TestDoctorDeviceStates(t *testing.T) {
	for _, tc := range []struct {
		status     int
		data, code string
	}{
		{200, `"is_connected":true,"is_logged_in":true`, "DEVICE_READY"},
		{200, `"is_connected":false,"is_logged_in":true`, "DEVICE_NOT_READY"},
		{200, `"is_connected":true,"is_logged_in":false`, "DEVICE_NOT_READY"},
		{200, `"is_connected":"true","is_logged_in":true`, "API_INCOMPATIBLE"},
		{200, `"is_connected":true,"is_logged_in":null`, "API_INCOMPATIBLE"},
		{200, `"is_logged_in":true`, "API_INCOMPATIBLE"},
		{200, `"is_connected":true`, "API_INCOMPATIBLE"},
		{200, `{"code":"SUCCESS","results":{"device_id":"other","is_connected":true,"is_logged_in":true}}`, "API_INCOMPATIBLE"},
		{404, `{"code":"NOT_FOUND"}`, "DEVICE_NOT_FOUND"},
		{404, `{"code":"NOT_FOUND"}` + strings.Repeat(" ", 65536), "API_INCOMPATIBLE"},
		{404, "missing", "API_INCOMPATIBLE"},
		{401, "", "API_AUTH_FAILED"},
		{403, "", "DEVICE_ACCESS_DENIED"},
		{503, "", "SERVER_UNAVAILABLE"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/health":
				fmt.Fprint(w, "OK")
			case "/app/info":
				fmt.Fprint(w, apiOK)
			default:
				w.WriteHeader(tc.status)
				if strings.HasPrefix(tc.data, `"`) {
					fmt.Fprintf(w, `{"code":"SUCCESS","results":{"device_id":"slot",%s}}`, tc.data)
				} else {
					fmt.Fprint(w, tc.data)
				}
			}
		}))
		checks := CheckServer(t.Context(), server.Client(), ServerTarget{BaseURL: server.URL, DeviceID: "slot", Credential: "user:secret"})
		server.Close()
		require.Equal(t, tc.code, checks[2].Code)
	}
}

func TestDoctorLargeHealth404(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, strings.Repeat("x", 65537))
		case "/gowa/app/info":
			fmt.Fprint(w, apiOK)
		default:
			t.Error("unexpected probe path")
		}
	}))
	defer server.Close()
	checks := CheckServer(t.Context(), server.Client(), ServerTarget{BaseURL: server.URL + "/gowa"})
	require.Equal(t, "HEALTH_PATH_MISSING", checks[0].Code)
	require.Equal(t, "warn", checks[0].Status)
	require.Equal(t, "API_OK", checks[1].Code)
}

func TestDoctorProbeFailures(t *testing.T) {
	var redirects atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirects.Add(1) }))
	defer other.Close()
	for _, tc := range []struct {
		health, api int
		body, code  string
	}{
		{503, 0, "", "SERVER_UNAVAILABLE"},
		{302, 0, "", "API_INCOMPATIBLE"},
		{200, 0, "<html>login</html>", "API_INCOMPATIBLE"},
		{200, 302, "", "API_INCOMPATIBLE"},
		{200, 401, "", "API_AUTH_FAILED"},
		{200, 403, "", "API_AUTH_FAILED"},
		{200, 404, `{"code":"NOT_FOUND"}`, "API_INCOMPATIBLE"},
		{200, 503, "", "SERVER_UNAVAILABLE"},
		{200, 200, "<html>login</html>", "API_INCOMPATIBLE"},
		{200, 200, `{"code":"SUCCESS","results":{"version":"CANARY"}}`, "API_INCOMPATIBLE"},
		{200, 200, `{"code":"SUCCESS"}`, "API_INCOMPATIBLE"},
		{200, 200, apiOK + strings.Repeat(" ", 65536), "API_INCOMPATIBLE"},
		{404, 200, apiOK, "API_AUTH_FAILED"}, // Device authentication still required.
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			status := tc.health
			if r.URL.Path != "/health" {
				if tc.api == 0 || r.URL.Path != "/app/info" {
					t.Error("unexpected request after failed check")
				}
				status = tc.api
			} else if tc.api != 0 && status == 200 {
				fmt.Fprint(w, "OK")
				return
			}
			w.Header().Set("Location", other.URL+"/CANARY")
			w.WriteHeader(status)
			fmt.Fprint(w, tc.body)
		}))
		target := ServerTarget{BaseURL: server.URL, DeviceID: "CANARY", Credential: "user:CANARY"}
		if tc.health == 404 {
			target.Credential = ""
		}
		checks := CheckServer(t.Context(), server.Client(), target)
		server.Close()
		require.Equal(t, tc.code, checks[len(checks)-1].Code)
		if tc.health == 404 {
			require.Equal(t, "HEALTH_PATH_MISSING", checks[0].Code)
			require.Equal(t, "warn", checks[0].Status)
			require.Equal(t, "API_OK", checks[1].Code)
		}
		b, err := json.Marshal(checks)
		require.NoError(t, err)
		require.NotContains(t, string(b), "CANARY")
		require.Zero(t, redirects.Load())
	}
}

func TestDoctorProbeTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.Equal(t, "SERVER_UNAVAILABLE", CheckServer(ctx, server.Client(), ServerTarget{BaseURL: server.URL})[0].Code)
	server.Close()
	require.Equal(t, "SERVER_UNAVAILABLE", CheckServer(t.Context(), server.Client(), ServerTarget{BaseURL: server.URL})[0].Code)
}

func TestDoctorInvalidTarget(t *testing.T) {
	for _, base := range []string{"", "//localhost", "http://localhost", "http://example.org", "https://user:CANARY@example.org", "https://example.org?", "https://example.org#", "https://example.org//api", "https://example.org/%2e%2e/", "https://example.org/p%2Fq", "https://example.org/%252e", "https://example.org/x/../y", "https://example.org:99999"} {
		require.False(t, ServerTarget{BaseURL: base}.Valid(), base)
	}
	for _, slot := range []string{".", "..", "a/../b", "./b", "a//b", "a\\b", " ", "a\nb"} {
		require.False(t, ServerTarget{BaseURL: "https://example.org", DeviceID: slot}.Valid())
	}
	require.True(t, ServerTarget{BaseURL: "http://[::1]/gowa"}.MatchesLocal("[::1]", "80", "/gowa"))
	require.False(t, ServerTarget{BaseURL: "https://localhost/gowa"}.MatchesLocal("localhost", "443", "/gowa"))
}

func TestMatchesLocalBind(t *testing.T) {
	for _, tc := range []struct {
		host, address string
		match         bool
	}{
		{"127.0.0.1", "[::1]", false}, {"127.0.0.1", "127.0.0.2", false},
		{"[::1]", "127.0.0.1", false}, {"0.0.0.0", "[::1]", false},
		{"[::]", "[::1]", true}, {"0.0.0.0", "127.0.0.1", true},
		{"127.0.0.1", "127.0.0.1", true}, {"localhost", "127.0.0.1", true},
		{"app.internal", "127.0.0.1", false},
	} {
		target := ServerTarget{BaseURL: "http://" + tc.address + ":3000"}
		require.Equal(t, tc.match, target.MatchesLocal(tc.host, "03000", ""), tc.host)
	}
}

func TestDoctorLoopbackTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, "OK")
			return
		}
		fmt.Fprint(w, apiOK)
	}))
	defer server.Close()
	target := ServerTarget{BaseURL: server.URL}
	require.Equal(t, "SERVER_UNAVAILABLE", CheckServer(t.Context(), http.DefaultClient, target)[0].Code)
	client := server.Client()
	client.Transport.(*http.Transport).Proxy = func(*http.Request) (*url.URL, error) {
		t.Error("proxy requested for loopback")
		return nil, nil
	}
	checks := CheckServer(t.Context(), client, target)
	require.Equal(t, "API_OK", checks[1].Code)
	require.Equal(t, "skip", checks[2].Status)
}

type probeTransport func(*http.Request) (*http.Response, error)

func (probe probeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return probe(r) }

func TestDoctorProbeSharedDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	client := &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
		got, ok := r.Context().Deadline()
		require.True(t, ok)
		require.Equal(t, deadline, got)
		body := map[string]string{
			"/health":                 "OK",
			"/app/info":               apiOK,
			"/devices/support/status": `{"code":"SUCCESS","results":{"device_id":"support","is_connected":true,"is_logged_in":true}}`,
		}[r.URL.Path]
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	checks := CheckServer(ctx, client, ServerTarget{BaseURL: "https://example.invalid", Credential: "user:CANARY", DeviceID: "support"})
	require.Len(t, checks, 3)
	require.Equal(t, "DEVICE_READY", checks[2].Code)
}
