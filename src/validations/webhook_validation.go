package validations

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"golang.org/x/net/http/httpguts"
)

// reservedWebhookHeaders are set by GOWA on every delivery. A custom header
// must not replace the body framing or a signature the receiver verifies.
var reservedWebhookHeaders = map[string]bool{
	"Content-Type":        true,
	"Content-Length":      true,
	"Host":                true,
	"Transfer-Encoding":   true,
	"Connection":          true,
	"X-Hub-Signature-256": true,
}

// ValidateWebhookHeaders checks custom webhook headers: valid names and
// values, and none of the headers GOWA sets itself (X-Webhook-* included).
func ValidateWebhookHeaders(headers map[string]string) error {
	for name, value := range headers {
		canonical := http.CanonicalHeaderKey(name)
		if !httpguts.ValidHeaderFieldName(name) {
			return pkgError.ValidationError(fmt.Sprintf("webhook header %q is not a valid header name", name))
		}
		if !httpguts.ValidHeaderFieldValue(value) {
			return pkgError.ValidationError(fmt.Sprintf("webhook header %q has an invalid value", canonical))
		}
		if reservedWebhookHeaders[canonical] || strings.HasPrefix(canonical, "X-Webhook-") {
			return pkgError.ValidationError(fmt.Sprintf("webhook header %q is set by GOWA and cannot be overridden", canonical))
		}
	}
	return nil
}

// ParseWebhookHeaders reads "Name: value" entries, as given in
// WHATSAPP_WEBHOOK_HEADERS or --webhook-headers. Both split on commas, so an
// entry that does not start with a header name continues the previous value:
// "Accept: a, b" stays one header.
func ParseWebhookHeaders(entries []string) (map[string]string, error) {
	headers := make(map[string]string)
	previous := ""
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, value, ok := strings.Cut(entry, ":")
		name = strings.TrimSpace(name)
		if !ok || !httpguts.ValidHeaderFieldName(name) {
			if previous == "" {
				return nil, pkgError.ValidationError(fmt.Sprintf("webhook header %q must look like \"Name: value\"", entry))
			}
			headers[previous] += ", " + entry
			continue
		}
		headers[name] = strings.TrimSpace(value)
		previous = name
	}
	if err := ValidateWebhookHeaders(headers); err != nil {
		return nil, err
	}
	return headers, nil
}

// ValidateWebhookURLs checks a comma-separated list of http(s) webhook URLs.
// An empty list is valid: it clears the device webhook.
func ValidateWebhookURLs(raw string) error {
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		u, err := url.Parse(part)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return pkgError.ValidationError(fmt.Sprintf("webhook_url %q must be an http or https URL", part))
		}
	}
	return nil
}

// ValidateDeviceWebhookConfig checks a device's webhook URLs and headers.
func ValidateDeviceWebhookConfig(cfg *chatstorage.DeviceWebhookConfig) error {
	if cfg == nil {
		return nil
	}
	if cfg.WebhookURL != nil {
		if err := ValidateWebhookURLs(*cfg.WebhookURL); err != nil {
			return err
		}
	}
	return ValidateWebhookHeaders(cfg.WebhookHeaders)
}

// ValidateProxyURL accepts the schemes whatsmeow's SetProxyAddress supports.
// An empty URL is valid: the device then uses WHATSAPP_PROXY.
func ValidateProxyURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") {
		// The URL can carry credentials, so it is not echoed back.
		return pkgError.ValidationError("proxy_url must be an http, https or socks5 URL with a host, such as socks5://user:pass@host:1080")
	}
	return nil
}
