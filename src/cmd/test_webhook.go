package cmd

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func init() {
	test := &cobra.Command{Use: "test", Short: "Test an isolated integration"}
	webhook := &cobra.Command{
		Use:   "webhook",
		Short: "Preview a synthetic webhook using GOWA_TEST_WEBHOOK_URL and GOWA_TEST_WEBHOOK_SECRET",
		RunE:  runTestWebhook,
	}
	configureReportCommand(webhook, "test webhook", "preview")
	webhook.Flags().Bool("send", false, "POST once to the isolated test receiver")
	test.AddCommand(webhook)
	rootCmd.AddCommand(test)
}

func validTestReceiver(u *url.URL, raw string) bool {
	if (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, ",# ") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		return err == nil && port != 0
	}
	return true
}

func testWebhookTransport() *http.Transport {
	return &http.Transport{DisableKeepAlives: true, ForceAttemptHTTP2: true}
}

func runTestWebhook(cmd *cobra.Command, _ []string) error {
	inherited := false
	cmd.InheritedFlags().VisitAll(func(f *pflag.Flag) { inherited = inherited || f.Changed })
	if inherited {
		return errors.New("unsupported webhook options")
	}
	send, _ := cmd.Flags().GetBool("send")
	mode := "preview"
	if send {
		mode = "send"
	}
	raw, secret := os.Getenv("GOWA_TEST_WEBHOOK_URL"), os.Getenv("GOWA_TEST_WEBHOOK_SECRET")
	u, err := url.Parse(raw)
	if err != nil || !validTestReceiver(u, raw) || config.WebhookSecretUnusable(secret) {
		return writeReport(cmd, cli.NewReport("test webhook", mode, "review_config", cli.Check{ID: "receiver", Status: "fail", Code: "WEBHOOK_TEST_INVALID"}))
	}
	var checks []cli.Check
	if u.Scheme == "http" {
		checks = append(checks, cli.Check{ID: "transport", Status: "warn", Code: "WEBHOOK_HTTP"})
	}
	delivery := cli.Check{ID: "delivery", Status: "skip", Code: "WEBHOOK_PREVIEW"}
	if send {
		body := []byte(`{"event":"gowa.test","device_id":"synthetic","payload":{"test":true}}`)
		ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, raw, bytes.NewReader(body))
		if err != nil || whatsapp.SignWebhookRequest(req, body, []byte(secret), time.Now()) != nil {
			report := cli.NewReport("test webhook", mode, "stop", cli.Check{ID: "delivery", Status: "fail", Code: "WEBHOOK_SIGNING_FAILED", Action: "stop"})
			report.Status = "error"
			return writeReport(cmd, report)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Webhook-Request-Id", uuid.NewString())
		req.Header.Set("X-Webhook-Attempt", "1")
		// One direct round trip ignores environment proxies and never follows redirects.
		transport := testWebhookTransport()
		resp, err := transport.RoundTrip(req)
		delivery = cli.Check{ID: "delivery", Status: "fail", Code: "WEBHOOK_UNREACHABLE", Action: "inspect_receiver"}
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				delivery = cli.Check{ID: "delivery", Status: "pass", Code: "WEBHOOK_ACCEPTED"}
			} else {
				delivery.Code = "WEBHOOK_REJECTED"
			}
		}
	}
	return writeReport(cmd, cli.NewReport("test webhook", mode, "none", append(checks, delivery)...))
}
