package validations

import (
	"strings"
	"testing"
)

func TestParseWebhookHeaders(t *testing.T) {
	headers, err := ParseWebhookHeaders([]string{"Authorization: Bearer a:b", " X-Tenant : 42 ", ""})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if headers["Authorization"] != "Bearer a:b" || headers["X-Tenant"] != "42" || len(headers) != 2 {
		t.Fatalf("headers = %v", headers)
	}

	for _, bad := range [][]string{
		{"no-colon"},
		{": value"},
		{"Bad Name: x"},
		{"Content-Type: text/plain"},
		{"x-hub-signature-256: forged"},
		{"X-Webhook-Request-Id: fixed"},
	} {
		if _, err := ParseWebhookHeaders(bad); err == nil {
			t.Errorf("ParseWebhookHeaders(%q) accepted", bad)
		}
	}
	if err := ValidateWebhookHeaders(map[string]string{"X-Ok": "line\r\nInjected: 1"}); err == nil {
		t.Error("header value with CRLF accepted")
	}
}

func TestValidateWebhookURLs(t *testing.T) {
	for _, ok := range []string{"", "https://a.example.com", "https://a.example.com, http://b.example.com/x"} {
		if err := ValidateWebhookURLs(ok); err != nil {
			t.Errorf("ValidateWebhookURLs(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"ftp://a.example.com", "a.example.com", "https://ok.example.com,notaurl"} {
		if err := ValidateWebhookURLs(bad); err == nil {
			t.Errorf("ValidateWebhookURLs(%q) accepted", bad)
		}
	}
}

func TestValidateProxyURL(t *testing.T) {
	for _, ok := range []string{"", "socks5://u:p@host:1080", "http://host:8080", "https://host"} {
		if err := ValidateProxyURL(ok); err != nil {
			t.Errorf("ValidateProxyURL(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"host:1080", "alice:s3cretpw@host:1080", "socks4://host:1080", "http://"} {
		err := ValidateProxyURL(bad)
		if err == nil {
			t.Errorf("ValidateProxyURL(%q) accepted", bad)
			continue
		}
		if strings.Contains(err.Error(), "s3cretpw") {
			t.Errorf("error echoes credentials: %v", err)
		}
	}
}
