package whatsapp

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/metrics"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
)

// maxWebhookRetryDelay caps the doubling wait between attempts.
const maxWebhookRetryDelay = time.Minute

// webhookRetryDelays returns the wait before each retry: the configured first
// delay, doubling, capped at maxWebhookRetryDelay.
func webhookRetryDelays() []time.Duration {
	attempts := max(config.WhatsappWebhookMaxAttempts, 1)
	delays := make([]time.Duration, 0, attempts-1)
	delay := config.WhatsappWebhookRetryDelay
	for range attempts - 1 {
		delays = append(delays, min(delay, maxWebhookRetryDelay))
		delay = min(delay*2, maxWebhookRetryDelay) // doubling a long delay must not overflow
	}
	return delays
}

// webhookDeliveryBudget is the longest one URL can take: every attempt timing
// out plus every retry wait. Deliveries run on this budget rather than the
// event handler's, so raising the retry settings takes effect.
func webhookDeliveryBudget() time.Duration {
	budget := time.Duration(max(config.WhatsappWebhookMaxAttempts, 1)) * config.WhatsappWebhookTimeout
	for _, delay := range webhookRetryDelays() {
		budget += delay
	}
	return budget
}

func submitWebhook(ctx context.Context, payload map[string]any, endpoint string, webhookConfig *chatstorage.DeviceWebhookConfig) error {
	// Device TLS is resolved separately from the signing secret. A nil device
	// config keeps the global bypass; an explicit device flag, including false,
	// replaces it. Secret selection is unchanged.
	webhookSecret := config.WhatsappWebhookSecret
	// Custom headers often carry the receiver's credentials, so global headers
	// go to global URLs only and device headers to the device's URLs only.
	headers := config.WhatsappWebhookHeaders

	if webhookConfig != nil {
		if webhookConfig.WebhookSecret != "" {
			webhookSecret = webhookConfig.WebhookSecret
		}
		headers = webhookConfig.WebhookHeaders
	}

	client := newWebhookHTTPClient(webhookConfig)

	postBody, err := json.Marshal(payload)
	if err != nil {
		return pkgError.WebhookError(fmt.Sprintf("Failed to marshal body: %v", err))
	}

	// Pass the body to NewRequestWithContext so it sets ContentLength and GetBody.
	// Building the request with a nil body makes Go fall back to chunked transfer
	// encoding with no Content-Length, which some receivers (notably PHP reading
	// php://input behind nginx/FPM) deliver to the application as an empty body.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(postBody))
	if err != nil {
		return pkgError.WebhookError(fmt.Sprintf("error when create http object %v", err))
	}

	secretKey := []byte(webhookSecret)
	signature, err := utils.GetMessageDigestOrSignature(postBody, secretKey)
	if err != nil {
		return pkgError.WebhookError(fmt.Sprintf("error when create signature %v", err))
	}

	for name, value := range headers {
		req.Header.Set(name, value)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%s", signature))
	// The request id stays the same across retries so a receiver can drop a
	// delivery it already processed.
	req.Header.Set("X-Webhook-Request-Id", uuid.NewString())

	delays := webhookRetryDelays()
	maxAttempts := len(delays) + 1
	var lastErr error

	for attempt := range maxAttempts {
		// Rewind the body for each attempt. GetBody returns a fresh reader while
		// leaving ContentLength intact, unlike assigning req.Body directly.
		body, err := req.GetBody()
		if err != nil {
			return pkgError.WebhookError(fmt.Sprintf("error when rewind body %v", err))
		}
		req.Body = body
		setWebhookTimestampSignature(req, postBody, secretKey, time.Now())
		req.Header.Set("X-Webhook-Attempt", strconv.Itoa(attempt+1))
		metrics.Inc(metrics.WebhookAttempts)

		resp, err := client.Do(req)
		if err == nil {
			// Drain small acknowledgements for HTTP/1 connection reuse. A
			// webhook receiver must not force an unbounded response read.
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				logrus.Infof("Successfully submitted webhook on attempt %d", attempt+1)
				metrics.Inc(metrics.WebhookDeliveries, "result", "success")
				return nil
			}
			err = fmt.Errorf("webhook returned status %d", resp.StatusCode)
		} else if requestErr, ok := err.(*url.Error); ok {
			// The URL may contain a private receiver token.
			err = requestErr.Err
		}
		lastErr = err
		logrus.Warnf("Attempt %d to submit webhook failed: %v", attempt+1, err)
		if attempt < maxAttempts-1 {
			// Wait on the context, not the wall clock, so a cancelled delivery
			// stops instead of sleeping through the remaining backoff.
			select {
			case <-ctx.Done():
				metrics.Inc(metrics.WebhookDeliveries, "result", "failure")
				return pkgError.WebhookError(fmt.Sprintf("error when submit webhook after %d attempts: %v", attempt+1, ctx.Err()))
			case <-time.After(delays[attempt]):
			}
		}
	}

	metrics.Inc(metrics.WebhookDeliveries, "result", "failure")
	return pkgError.WebhookError(fmt.Sprintf("error when submit webhook after %d attempts: %v", maxAttempts, lastErr))
}

// setWebhookTimestampSignature signs "<timestamp>.<body>" so a receiver can
// reject a captured request replayed later: it checks the signature and that
// X-Webhook-Timestamp is recent. X-Hub-Signature-256 covers the body alone.
func setWebhookTimestampSignature(req *http.Request, body, secret []byte, now time.Time) {
	timestamp := strconv.FormatInt(now.Unix(), 10)
	signature, err := utils.GetMessageDigestOrSignature(append([]byte(timestamp+"."), body...), secret)
	if err != nil {
		return
	}
	req.Header.Set("X-Webhook-Timestamp", timestamp)
	req.Header.Set("X-Webhook-Signature-256", "sha256="+signature)
}

// effectiveWebhookInsecureSkipVerify chooses the TLS bypass for one delivery.
//
// DeviceWebhookConfig.WebhookInsecureSkipVerify is a bool, so it cannot
// represent "unset". Callers pass a nil config when the device did not
// override webhook delivery (global URLs, or no stored device webhook). The
// process-wide WHATSAPP_WEBHOOK_INSECURE_SKIP_VERIFY value applies only in
// that case. A non-nil config carries the stored device flag: false means
// verify certificates and wins over a global bypass.
func effectiveWebhookInsecureSkipVerify(webhookConfig *chatstorage.DeviceWebhookConfig) bool {
	if webhookConfig != nil {
		return webhookConfig.WebhookInsecureSkipVerify
	}
	return config.WhatsappWebhookInsecureSkipVerify
}

// Pool connections across deliveries, keeping verified TLS separate from
// explicitly unverified connections even when the target host is the same.
var (
	webhookTransport         = newWebhookTransport(false)
	insecureWebhookTransport = newWebhookTransport(true)
)

func newWebhookTransport(skipVerify bool) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: skipVerify}
	return transport
}

func newWebhookHTTPClient(webhookConfig *chatstorage.DeviceWebhookConfig) *http.Client {
	transport := webhookTransport
	if effectiveWebhookInsecureSkipVerify(webhookConfig) {
		transport = insecureWebhookTransport
	}
	return &http.Client{Timeout: config.WhatsappWebhookTimeout, Transport: transport}
}
