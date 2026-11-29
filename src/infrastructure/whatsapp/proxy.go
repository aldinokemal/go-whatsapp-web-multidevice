package whatsapp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"go.mau.fi/whatsmeow"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// errDeviceProxyUnavailable fails every connection of a device whose own proxy
// cannot be applied, so the device never falls back to a direct or shared route.
var errDeviceProxyUnavailable = errors.New("device proxy is configured but could not be applied")

// errDeviceRegistryUnreadable refuses a proxy change while the registry, which says
// which slot and so which proxy a restored session belongs to, cannot be read.
var errDeviceRegistryUnreadable = errors.New("device registry cannot be read yet; device proxies can be changed once it can")

// registryRetryInterval is how often a device registry that could not be read at
// startup is read again.
var registryRetryInterval = 30 * time.Second

// refuseConnections is installed as the client's proxy when the device's own
// proxy cannot be applied or loaded.
func refuseConnections(*http.Request) (*url.URL, error) {
	return nil, errDeviceProxyUnavailable
}

// applyProxy routes the client through the device's own proxy when it has one,
// and through WHATSAPP_PROXY otherwise. A device proxy that cannot be applied
// blocks the client's connections rather than letting it connect another way.
// Every route is a single whatsmeow setter, each installing a fresh clone of
// http.DefaultTransport, so nothing of the previous route is left behind and
// the client never passes through an intermediate one.
func applyProxy(client *whatsmeow.Client, deviceID, deviceProxy string, logger waLog.Logger) {
	if deviceProxy == "" {
		// whatsmeow's default route: NewClient clones http.DefaultTransport, which
		// reads the proxy environment.
		proxyURL := config.WhatsappProxy
		if proxyURL == "" {
			client.SetProxy(http.ProxyFromEnvironment)
		} else if err := client.SetProxyAddress(proxyURL); err != nil {
			client.SetProxy(http.ProxyFromEnvironment)
			// url.Parse errors include the raw URL, so log only its scheme and host.
			reason := err.Error()
			if errors.As(err, new(*url.Error)) {
				reason = utils.FormatProxyParseFailure(proxyURL)
			}
			logger.Errorf("failed to apply WHATSAPP_PROXY for device %s: %s", deviceID, reason)
		} else {
			logger.Infof("applied outbound proxy from WHATSAPP_PROXY for device %s", deviceID)
		}
		return
	}

	if err := validations.ValidateDeviceProxy(context.Background(), deviceProxy); err != nil {
		client.SetProxy(refuseConnections)
		logger.Errorf("failed to apply proxy %s for device %s, blocking its connections: %v", redactProxyURL(deviceProxy), deviceID, err)
		return
	}
	// SetProxy with the URL itself, not SetProxyAddress: whatsmeow's SOCKS setter
	// only swaps the dialer and keeps the environment's proxy, so an HTTPS_PROXY
	// would become the SOCKS destination. net/http dials socks5 proxies itself.
	// The URL was validated above, so it parses.
	u, _ := url.Parse(deviceProxy)
	client.SetProxy(http.ProxyURL(u))
	logger.Infof("applied outbound proxy %s for device %s", redactProxyURL(deviceProxy), deviceID)
}

// deviceProxyURL returns the proxy stored for a registry slot, or "" when it has none.
func deviceProxyURL(repo domainChatStorage.IChatStorageRepository, deviceID string) (string, error) {
	if repo == nil || deviceID == "" {
		return "", nil
	}
	proxyURL, err := repo.GetDeviceProxyURL(deviceID)
	if err != nil || proxyURL == nil {
		return "", err
	}
	return *proxyURL, nil
}

// redactProxyURL returns a form of the proxy URL safe for logs and API responses:
// only its scheme, hostname and port, with "***@" standing for any userinfo, so a
// token in the credentials, path, query or fragment never shows. A parse without a
// host counts as unparseable: "user:pass@host:1080" reads as scheme "user" with the
// credentials left in Opaque.
func redactProxyURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "<unparseable-proxy-url>"
	}
	userinfo := ""
	if u.User != nil {
		userinfo = "***@"
	}
	// u.Host is the hostname and port, brackets kept around an IPv6 address.
	return u.Scheme + "://" + userinfo + u.Host
}
