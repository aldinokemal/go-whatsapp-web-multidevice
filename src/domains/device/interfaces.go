package device

import (
	"context"
	"go.mau.fi/whatsmeow/types"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
)

// IDeviceUsecase defines device lifecycle operations.
type IDeviceUsecase interface {
	ListDevices(ctx context.Context, request pagination.Request) (pagination.Page[Device], error)
	GetDevice(ctx context.Context, deviceID string) (*Device, error)
	// AddDevice creates a new device. A non-nil webhook applies the full device-specific
	// webhook configuration (url, secret, events, insecure_skip_verify) at creation time.
	AddDevice(ctx context.Context, deviceID string, webhook *chatstorage.DeviceWebhookConfig) (*Device, error)
	RemoveDevice(ctx context.Context, deviceID string) error
	LoginDevice(ctx context.Context, deviceID string) (app.LoginResponse, error)
	LoginDeviceWithCode(ctx context.Context, deviceID string, phone string) (string, error)
	LogoutDevice(ctx context.Context, deviceID string) error
	ReconnectDevice(ctx context.Context, deviceID string) error
	GetStatus(ctx context.Context, deviceID string) (isConnected bool, isLoggedIn bool, err error)
	// PasskeyChallenge, PasskeyResponse, and PasskeyConfirm drive passkey pairing.
	PasskeyChallenge(ctx context.Context, deviceID string) (app.PasskeyChallengeResponse, error)
	PasskeyResponse(ctx context.Context, deviceID string, assertion *types.WebAuthnResponse) error
	PasskeyConfirm(ctx context.Context, deviceID string) error
	// SetDeviceWebhook sets the webhook URL for a specific device.
	SetDeviceWebhook(ctx context.Context, deviceID string, webhookURL string) error
	// GetDeviceWebhook retrieves the webhook URL for a specific device.
	GetDeviceWebhook(ctx context.Context, deviceID string) (string, error)
	// SetDeviceWebhookConfig sets the complete webhook configuration for a specific device.
	SetDeviceWebhookConfig(ctx context.Context, deviceID string, config *chatstorage.DeviceWebhookConfig) error
	// GetDeviceWebhookConfig retrieves the complete webhook configuration for a specific device.
	GetDeviceWebhookConfig(ctx context.Context, deviceID string) (*chatstorage.DeviceWebhookConfig, error)
	// SetDeviceProxy stores the device's outbound proxy ("" falls back to
	// WHATSAPP_PROXY) and reconnects a connected device to apply it.
	SetDeviceProxy(ctx context.Context, deviceID string, proxyURL string) (ProxySettings, error)
	// GetDeviceProxy returns the device's proxy settings with credentials masked.
	GetDeviceProxy(ctx context.Context, deviceID string) (ProxySettings, error)
	// CheckDeviceProxy tests whether WhatsApp Web is reachable through proxyURL,
	// or through the device's effective proxy when proxyURL is empty.
	CheckDeviceProxy(ctx context.Context, deviceID string, proxyURL string) (ProxyCheck, error)
}

// ProxySettings describes a device's proxy. URLs are masked: credentials never
// leave the server once stored.
type ProxySettings struct {
	DeviceID string `json:"device_id"`
	// ProxyURL is the device's own proxy; empty means it uses the global one.
	ProxyURL string `json:"proxy_url"`
	// EffectiveProxyURL is what the connection uses: ProxyURL, else WHATSAPP_PROXY, else "" (direct).
	EffectiveProxyURL string `json:"effective_proxy_url"`
	// Reconnected is true when a connected device was reconnected to apply a change.
	Reconnected bool `json:"reconnected"`
}

// ProxyCheck is the result of reaching WhatsApp Web through a proxy.
type ProxyCheck struct {
	ProxyURL   string `json:"proxy_url"`
	Reachable  bool   `json:"reachable"`
	StatusCode int    `json:"status_code,omitempty"`
	LatencyMS  int64  `json:"latency_ms"`
	Error      string `json:"error,omitempty"`
}
