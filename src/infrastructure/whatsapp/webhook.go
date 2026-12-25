package whatsapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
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

// webhookRetryLimit doubles the upper bound from 1s to 60s. The first
// retry is index zero. Six doublings already exceed the cap.
func webhookRetryLimit(retry int) time.Duration {
	return min(time.Second<<min(retry, 6), time.Minute)
}

// Equal jitter keeps half the wait fixed and randomizes the other half.
func webhookRetryDelay(retry int) time.Duration {
	half := webhookRetryLimit(retry) / 2
	jitter, err := rand.Int(rand.Reader, big.NewInt(int64(half)))
	if err != nil {
		return half
	}
	return half + time.Duration(jitter.Int64())
}

// webhookDeliveryBudget covers every attempt and retry wait for one URL.
// The default is 65s: five 10s timeouts plus maximum waits of 1s, 2s, 4s and 8s.
// Delivery has its own deadline, independent of payload preparation.
func webhookDeliveryBudget() time.Duration {
	attempts := max(config.WhatsappWebhookMaxAttempts, 1)
	budget := time.Duration(attempts) * config.WhatsappWebhookTimeout
	for retry := range attempts - 1 {
		budget += webhookRetryLimit(retry)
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
		return pkgError.WebhookError("could not create webhook request")
	}

	secretKey := []byte(webhookSecret)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	req.Header.Set("Content-Type", "application/json")
	// The request id stays the same across retries so a receiver can drop a
	// delivery it already processed.
	req.Header.Set("X-Webhook-Request-Id", uuid.NewString())

	maxAttempts := max(config.WhatsappWebhookMaxAttempts, 1)
	var lastErr error

	for attempt := range maxAttempts {
		if qrLoginOver(ctx, payload) {
			return pkgError.WebhookError("the QR login is over")
		}
		// Rewind the body for each attempt. GetBody returns a fresh reader while
		// leaving ContentLength intact, unlike assigning req.Body directly.
		body, err := req.GetBody()
		if err != nil {
			return pkgError.WebhookError(fmt.Sprintf("error when rewind body %v", err))
		}
		req.Body = body
		if err := SignWebhookRequest(req, postBody, secretKey, time.Now()); err != nil {
			return pkgError.WebhookError(fmt.Sprintf("error when create signature %v", err))
		}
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
		} else {
			// Transport and redirect errors can both contain a private URL.
			err = pkgError.WebhookError("webhook transport failed")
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
			case <-time.After(webhookRetryDelay(attempt)):
			}
		}
	}

	metrics.Inc(metrics.WebhookDeliveries, "result", "failure")
	return pkgError.WebhookError(fmt.Sprintf("error when submit webhook after %d attempts: %v", maxAttempts, lastErr))
}

// SignWebhookRequest signs "<timestamp>.<body>" so a receiver can
// reject a captured request replayed later: it checks the signature and that
// X-Webhook-Timestamp is recent. X-Hub-Signature-256 covers the body alone.
func SignWebhookRequest(req *http.Request, body, secret []byte, at time.Time) error {
	digest, err := utils.GetMessageDigestOrSignature(body, secret)
	if err != nil {
		return err
	}
	timestamp := strconv.FormatInt(at.Unix(), 10)
	signature, err := utils.GetMessageDigestOrSignature(append([]byte(timestamp+"."), body...), secret)
	if err != nil {
		return err
	}
	req.Header.Set("X-Hub-Signature-256", "sha256="+digest)
	req.Header.Set("X-Webhook-Timestamp", timestamp)
	req.Header.Set("X-Webhook-Signature-256", "sha256="+signature)
	return nil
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
	// Deliveries usually share one host, up to 64 at a time. The default of 2
	// idle connections closes the rest after every burst.
	transport.MaxIdleConnsPerHost = 64
	return transport
}

func newWebhookHTTPClient(webhookConfig *chatstorage.DeviceWebhookConfig) *http.Client {
	transport := webhookTransport
	if effectiveWebhookInsecureSkipVerify(webhookConfig) {
		transport = insecureWebhookTransport
	}
	return &http.Client{Timeout: config.WhatsappWebhookTimeout, Transport: transport}
}
