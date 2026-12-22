package cmd

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/stretchr/testify/require"
)

func runWebhookCLI(t *testing.T, env []string, exit int, args ...string) string {
	t.Helper()
	dir := t.TempDir()
	out, stderr, rc := runCLI(t, dir, env, append([]string{"test", "webhook", "--json"}, args...)...)
	require.Equal(t, exit, rc)
	require.Empty(t, stderr)
	require.Empty(t, dirEntries(t, dir))
	var report cli.Report
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	require.Equal(t, "test webhook", report.Command)
	require.Equal(t, exit, cli.ExitCode(report))
	for _, private := range []string{"canary", "gowa.test", "127.0.0.1"} {
		require.NotContains(t, out, private)
	}
	return out
}

func TestWebhookPreviewDoesNotSend(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()
	env := []string{"GOWA_TEST_WEBHOOK_URL=" + srv.URL, "GOWA_TEST_WEBHOOK_SECRET=canary-test"}
	out := runWebhookCLI(t, env, 0)
	require.Contains(t, out, "WEBHOOK_PREVIEW")
	require.Contains(t, out, "WEBHOOK_HTTP")
	for _, arg := range []string{"--send=canary", "--webhook=canary", "canary"} {
		require.Contains(t, runWebhookCLI(t, env, 2, "--send", arg), "INVALID_ARGUMENTS")
	}
	require.Zero(t, calls.Load())
}

func TestWebhookProbeHTTP2(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	tr := testWebhookTransport()
	require.Nil(t, tr.Proxy)
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, nil)
	require.NoError(t, err)
	res, err := tr.RoundTrip(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, 2, res.ProtoMajor)
}

func TestWebhookSingleDelivery(t *testing.T) {
	var calls atomic.Int32
	var header http.Header
	var body, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		header, body, method = r.Header, string(b), r.Method
		w.WriteHeader(202)
	}))
	env := []string{"GOWA_TEST_WEBHOOK_URL=" + srv.URL + "/canary", "GOWA_TEST_WEBHOOK_SECRET=canary-test", "WHATSAPP_WEBHOOK_SECRET=canary-production", "WHATSAPP_WEBHOOK_HEADERS=Authorization: canary,X-Private: canary", "GOWA_CLI_AUTH=admin:canary"}
	defer srv.Close()
	require.Contains(t, runWebhookCLI(t, env, 0, "--send"), "WEBHOOK_ACCEPTED")
	srv.Close()
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, "POST", method)
	require.Equal(t, `{"event":"gowa.test","device_id":"synthetic","payload":{"test":true}}`, body)
	require.Equal(t, "application/json", header.Get("Content-Type"))
	for _, name := range []string{"Authorization", "Cookie", "X-Private"} {
		require.Empty(t, header.Get(name))
	}
	require.NotEmpty(t, header.Get("X-Webhook-Request-Id"))
	require.Equal(t, "1", header.Get("X-Webhook-Attempt"))
	ts := header.Get("X-Webhook-Timestamp")
	stamp, err := strconv.ParseInt(ts, 10, 64)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now(), time.Unix(stamp, 0), 10*time.Second)
	for name, msg := range map[string]string{"X-Hub-Signature-256": body, "X-Webhook-Signature-256": ts + "." + body} {
		mac := hmac.New(sha256.New, []byte("canary-test"))
		mac.Write([]byte(msg))
		require.Equal(t, "sha256="+hex.EncodeToString(mac.Sum(nil)), header.Get(name))
	}
	require.Contains(t, runWebhookCLI(t, env, 1, "--send"), "WEBHOOK_UNREACHABLE")
}

func TestWebhookIsolation(t *testing.T) {
	var productionCalls, testCalls atomic.Int32
	production := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { productionCalls.Add(1) }))
	defer production.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		testCalls.Add(1)
		if r.URL.Path == "/retry" {
			http.Error(w, "canary", 503)
			return
		}
		http.Redirect(w, r, production.URL, 307)
	}))
	defer srv.Close()
	env := []string{"WHATSAPP_WEBHOOK=" + production.URL, "WHATSAPP_WEBHOOK_SECRET=canary", "HTTP_PROXY=" + production.URL}
	probe := func(url, key string) string {
		return runWebhookCLI(t, append(env, "GOWA_TEST_WEBHOOK_URL="+url, "GOWA_TEST_WEBHOOK_SECRET="+key), 1, "--send")
	}
	for _, url := range []string{"", srv.URL + "#", srv.URL + "," + production.URL, strings.Replace(srv.URL, "//", "//user:canary@", 1), "file:///canary", "http://localhost:65536"} {
		require.Contains(t, probe(url, "canary-test"), "WEBHOOK_TEST_INVALID")
	}
	for _, key := range []string{"", "secret", "super-secret-key", "your-private-key"} {
		require.Contains(t, probe(srv.URL, key), "WEBHOOK_TEST_INVALID")
	}
	require.Zero(t, testCalls.Load())
	require.Contains(t, probe(srv.URL, "canary-test"), "WEBHOOK_REJECTED")
	require.Equal(t, int32(1), testCalls.Load())
	require.Contains(t, probe(srv.URL+"/retry", "canary-test"), "WEBHOOK_REJECTED")
	require.Equal(t, int32(2), testCalls.Load())
	// Go bypasses HTTP_PROXY for literal loopback addresses and "localhost".
	// An uppercase hostname still resolves locally but exercises proxy selection.
	localURL := strings.Replace(srv.URL, "127.0.0.1", "LOCALHOST", 1)
	require.Contains(t, probe(localURL+"/retry", "canary-test"), "WEBHOOK_REJECTED")
	require.Equal(t, int32(3), testCalls.Load())
	require.Zero(t, productionCalls.Load())
}
