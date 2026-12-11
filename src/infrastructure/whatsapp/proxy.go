package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	waLog "go.mau.fi/whatsmeow/util/log"
	"golang.org/x/net/proxy"
)

// redactProxyURL returns a form of the proxy URL safe for logging: the
// userinfo (and any unparseable URL entirely) is masked so credentials from
// WHATSAPP_PROXY never reach the logs. A parse without a host counts as
// unparseable: "user:pass@host:1080" reads as scheme "user" with the
// credentials left in Opaque, which Redacted would print unchanged.
func redactProxyURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "<unparseable-proxy-url>"
	}
	if u.User != nil {
		// Redacted keeps the username, which can be an access token, and
		// url.User("***") would print escaped, so write the mask as text.
		u.User = nil
		return strings.Replace(u.String(), "//", "//***@", 1)
	}
	return u.Redacted()
}

// RedactProxyURL masks a proxy URL's credentials for API responses and logs.
func RedactProxyURL(raw string) string { return redactProxyURL(raw) }

// effectiveProxyURL returns the device's own proxy, else WHATSAPP_PROXY.
func effectiveProxyURL(storage domainChatStorage.IChatStorageRepository, deviceID string) string {
	if storage != nil && deviceID != "" {
		own, err := storage.GetDeviceProxyURL(deviceID)
		if err != nil {
			logrus.Warnf("Could not read the proxy of device %s, using WHATSAPP_PROXY: %v", deviceID, err)
		} else if own != "" {
			return own
		}
	}
	return config.WhatsappProxy
}

// applyClientProxy points the client's websocket and media transport at
// proxyURL. Empty restores whatsmeow's default, which follows HTTPS_PROXY.
// whatsmeow reads the transport on Connect, so a connected client keeps its
// current route until it reconnects.
func applyClientProxy(client *whatsmeow.Client, proxyURL string, logger waLog.Logger, deviceID string) {
	if proxyURL == "" {
		client.SetProxy(http.ProxyFromEnvironment)
		return
	}
	if err := client.SetProxyAddress(proxyURL); err != nil {
		// url.Parse errors include the raw URL, so log only its scheme and host.
		reason := err.Error()
		if errors.As(err, new(*url.Error)) {
			reason = utils.FormatProxyParseFailure(proxyURL)
		}
		logger.Errorf("failed to apply proxy %q for device %s: %s", redactProxyURL(proxyURL), deviceID, reason)
		return
	}
	logger.Infof("applied outbound proxy %s for device %s", redactProxyURL(proxyURL), deviceID)
}

// ApplyDeviceProxy applies the device's current proxy setting to its client
// and reconnects a connected client so the websocket uses it. It reports
// whether a reconnect happened.
func (m *DeviceManager) ApplyDeviceProxy(deviceID string) (bool, error) {
	inst, ok := m.GetDevice(deviceID)
	if !ok {
		return false, fmt.Errorf("device %s not found", deviceID)
	}
	client := inst.GetClient()
	if client == nil {
		// The proxy is read when the client is created at login.
		return false, nil
	}
	// Disconnect before swapping the transport so the socket is not using it.
	// shortcut: whatsmeow swaps the media transport without a lock, so a media
	// transfer still running can race the swap; needs a locked setter upstream.
	wasConnected := client.IsConnected()
	if wasConnected {
		client.Disconnect()
	}
	applyClientProxy(client, effectiveProxyURL(m.storage, deviceID), waLog.Stdout(fmt.Sprintf("Client-%s", deviceID), config.WhatsappLogLevel, true), deviceID)
	if !wasConnected {
		return false, nil
	}
	return true, client.Connect()
}

// ProxyCheck is the result of CheckProxy.
type ProxyCheck struct {
	Reachable  bool   `json:"reachable"`
	StatusCode int    `json:"status_code,omitempty"`
	LatencyMS  int64  `json:"latency_ms"`
	Error      string `json:"error,omitempty"`
}

// proxyCheckTarget is the WhatsApp Web host the websocket connects to.
var proxyCheckTarget = "https://web.whatsapp.com/"

// CheckProxy opens an HTTPS request to WhatsApp Web through proxyURL, built
// the way whatsmeow's SetProxyAddress builds its transport. Empty checks the
// direct route. Errors never include the proxy URL, which may hold credentials.
func CheckProxy(ctx context.Context, proxyURL string) ProxyCheck {
	transport := (http.DefaultTransport.(*http.Transport)).Clone()
	if proxyURL != "" {
		parsed, err := url.Parse(proxyURL)
		if err != nil {
			return ProxyCheck{Error: "proxy_url could not be parsed"}
		}
		switch parsed.Scheme {
		case "http", "https":
			transport.Proxy = http.ProxyURL(parsed)
		case "socks5":
			dialer, err := proxy.FromURL(parsed, &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second})
			if err != nil {
				return ProxyCheck{Error: "socks5 proxy could not be configured"}
			}
			transport.Proxy = nil
			transport.DialContext = dialer.(proxy.ContextDialer).DialContext
		default:
			return ProxyCheck{Error: fmt.Sprintf("unsupported proxy scheme %q", parsed.Scheme)}
		}
	}
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second}
	defer client.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, proxyCheckTarget, nil)
	if err != nil {
		return ProxyCheck{Error: err.Error()}
	}
	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return ProxyCheck{LatencyMS: latency, Error: proxyCheckFailure(err)}
	}
	resp.Body.Close()
	return ProxyCheck{Reachable: true, StatusCode: resp.StatusCode, LatencyMS: latency}
}

// proxyCheckFailure reduces a transport error to a fixed reason. The raw error
// can quote bytes from whatever answered (an internal service, a proxy page),
// so it is never returned to the caller.
func proxyCheckFailure(err error) string {
	var dnsErr *net.DNSError
	var netErr net.Error
	reason := strings.ToLower(err.Error())
	switch {
	case errors.As(err, &dnsErr):
		return "host not found"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timed out"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case strings.Contains(reason, "407") || strings.Contains(reason, "authentication failed"):
		return "proxy refused the credentials"
	case strings.Contains(reason, "tls") || strings.Contains(reason, "certificate") || strings.Contains(reason, "x509"):
		return "TLS handshake failed"
	default:
		return "connection failed"
	}
}
