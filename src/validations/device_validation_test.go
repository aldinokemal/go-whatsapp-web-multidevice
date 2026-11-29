package validations

import (
	"context"
	"errors"
	"testing"

	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/assert"
)

func TestValidateDeviceProxy(t *testing.T) {
	tests := []struct {
		name     string
		proxyURL string
		valid    bool
	}{
		{name: "empty clears", proxyURL: "", valid: true},
		{name: "socks5 with credentials", proxyURL: "socks5://user:s3cret@relay.internal:1080", valid: true},
		{name: "http", proxyURL: "http://relay.internal:3128", valid: true},
		{name: "https", proxyURL: "https://user:s3cret@relay.internal:443", valid: true},
		{name: "unsupported scheme", proxyURL: "ftp://user:s3cret@relay.internal:21", valid: false},
		{name: "socks4 is not supported by whatsmeow", proxyURL: "socks4://relay.internal:1080", valid: false},
		{name: "missing scheme with credentials", proxyURL: "user:s3cret@relay.internal:1080", valid: false},
		{name: "missing scheme", proxyURL: "relay.internal:1080", valid: false},
		{name: "missing host", proxyURL: "socks5://", valid: false},
		{name: "port without a host", proxyURL: "http://:3128", valid: false},
		{name: "port out of range", proxyURL: "socks5://relay.internal:70000", valid: false},
		{name: "trailing slash", proxyURL: "http://relay.internal:3128/", valid: true},
		{name: "path", proxyURL: "socks5://relay.internal:1080/s3cret", valid: false},
		{name: "query", proxyURL: "socks5://relay.internal:1080?token=s3cret", valid: false},
		{name: "empty query", proxyURL: "socks5://relay.internal:1080/?", valid: false},
		{name: "fragment", proxyURL: "socks5://relay.internal:1080#s3cret", valid: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateDeviceProxy(context.Background(), tt.proxyURL)
			if tt.valid {
				assert.NoError(t, err)
				return
			}
			var validation pkgError.ValidationError
			assert.True(t, errors.As(err, &validation), "got %v", err)
			assert.NotContains(t, err.Error(), "s3cret")
		})
	}
}
