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
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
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

// Resolve the proxy only after registry adoption identifies the actual slot.
// A failed read must not route the device through the global or default proxy.
func (m *DeviceManager) applyClientProxy(client *whatsmeow.Client, deviceID string, calls *VoiceCalls) error {
	// Relay media uses a separate UDP socket. Fail closed on proxy lookup
	// errors and never silently bypass a device's proxy.
	if calls != nil {
		calls.setDirect(false)
	}
	proxyURL := config.WhatsappProxy
	if m.storage != nil {
		own, err := m.storage.GetDeviceProxyURL(deviceID)
		if err != nil {
			return fmt.Errorf("read proxy for device %s: %w", deviceID, err)
		}
		if own != "" {
			proxyURL = own
		}
	}
	if proxyURL == "" {
		client.SetProxy(http.ProxyFromEnvironment)
		if calls != nil {
			req, _ := http.NewRequest(http.MethodGet, "https://web.whatsapp.com", nil)
			proxy, err := http.ProxyFromEnvironment(req)
			calls.setDirect(err == nil && proxy == nil)
		}
		return nil
	}
	if err := client.SetProxyAddress(proxyURL); err != nil {
		// url.Parse errors include the raw URL, so report only the scheme and host.
		return fmt.Errorf("failed to apply proxy for device %s: %s", deviceID, utils.FormatProxyParseFailure(proxyURL))
	}
	client.Log.Infof("applied outbound proxy %s for device %s", redactProxyURL(proxyURL), deviceID)
	return nil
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
	calls := inst.VoiceCalls(client)
	calls.Disconnect()
	if wasConnected {
		client.Disconnect()
	}
	if err := m.applyClientProxy(client, deviceID, calls); err != nil {
		// Stop any pending automatic reconnect on the previous route.
		client.Disconnect()
		return false, err
	}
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
