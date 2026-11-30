package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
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

// clientPairing reports whether a client is pairing: not logged in yet, with the
// socket of a QR or phone-code login open. A variable so tests can stand in for that
// socket, which only WhatsApp's servers can open.
var clientPairing = func(client *whatsmeow.Client) bool {
	return client.Store.ID == nil && client.IsConnected()
}

// refuseConnections is installed as the client's proxy when the device's own
// proxy cannot be applied or loaded.
func refuseConnections(*http.Request) (*url.URL, error) {
	return nil, errDeviceProxyUnavailable
}

// clientRoute is the transport of all of a client's HTTP clients: the websocket, the
// pre-login websocket and media. whatsmeow's proxy setters overwrite the Transport
// of those clients while uploads and downloads read it; a clientRoute instead swaps
// the transport it forwards to, so a route change never races with a request.
type clientRoute struct {
	transport atomic.Pointer[http.Transport]
	// blocked is set while the route refuses connections because the device's own
	// route could not be applied.
	blocked atomic.Bool
}

func (r *clientRoute) RoundTrip(req *http.Request) (*http.Response, error) {
	return r.transport.Load().RoundTrip(req)
}

// use sends new requests through proxy, on a fresh clone of http.DefaultTransport so
// nothing of the previous route is left behind. Requests already sent finish on the
// route they started on.
func (r *clientRoute) use(proxy func(*http.Request) (*url.URL, error), blocked bool) {
	transport := (http.DefaultTransport.(*http.Transport)).Clone()
	transport.Proxy = proxy
	r.blocked.Store(blocked)
	if old := r.transport.Swap(transport); old != nil {
		old.CloseIdleConnections()
	}
}

// clientRoutes maps each client made by newClient to its route. The keys are weak, so
// a discarded client is not kept alive, and its entry goes with it.
var clientRoutes sync.Map

// newClient creates a whatsmeow client whose HTTP clients all go through one
// clientRoute, routed through the proxy environment, as whatsmeow's own are, until
// applyProxy routes it.
func newClient(device *store.Device, log waLog.Logger) *whatsmeow.Client {
	client := whatsmeow.NewClient(device, log)
	route := &clientRoute{}
	route.use(http.ProxyFromEnvironment, false)
	client.SetPreLoginHTTPClient(&http.Client{Transport: route})
	client.SetWebsocketHTTPClient(&http.Client{Transport: route})
	client.SetMediaHTTPClient(&http.Client{Transport: route})
	key := weak.Make(client)
	clientRoutes.Store(key, route)
	runtime.AddCleanup(client, func(key weak.Pointer[whatsmeow.Client]) { clientRoutes.Delete(key) }, key)
	return client
}

func routeOf(client *whatsmeow.Client) *clientRoute {
	route, _ := clientRoutes.Load(weak.Make(client))
	return route.(*clientRoute)
}

// whatsappProxy turns WHATSAPP_PROXY into a proxy func, accepting the schemes
// whatsmeow's SetProxyAddress accepts.
func whatsappProxy(addr string) (func(*http.Request) (*url.URL, error), error) {
	u, err := url.Parse(addr)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "http", "https", "socks5":
		return http.ProxyURL(u), nil
	}
	return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
}

// applyProxy routes the client through the device's own proxy when it has one,
// and through WHATSAPP_PROXY otherwise. A device proxy that cannot be applied
// blocks the client's connections rather than letting it connect another way.
func applyProxy(client *whatsmeow.Client, deviceID, deviceProxy string, logger waLog.Logger) {
	route := routeOf(client)
	if deviceProxy == "" {
		proxyURL := config.WhatsappProxy
		if proxyURL == "" {
			route.use(http.ProxyFromEnvironment, false)
		} else if proxy, err := whatsappProxy(proxyURL); err != nil {
			route.use(http.ProxyFromEnvironment, false)
			// url.Parse errors include the raw URL, so log only its scheme and host.
			reason := err.Error()
			if errors.As(err, new(*url.Error)) {
				reason = utils.FormatProxyParseFailure(proxyURL)
			}
			logger.Errorf("failed to apply WHATSAPP_PROXY for device %s: %s", deviceID, reason)
		} else {
			route.use(proxy, false)
			logger.Infof("applied outbound proxy from WHATSAPP_PROXY for device %s", deviceID)
		}
		return
	}

	if err := validations.ValidateDeviceProxy(context.Background(), deviceProxy); err != nil {
		route.use(refuseConnections, true)
		logger.Errorf("failed to apply proxy %s for device %s, blocking its connections: %v", redactProxyURL(deviceProxy), deviceID, err)
		return
	}
	// The URL itself, not a SOCKS dialer: one under the environment's proxy would make
	// an HTTPS_PROXY the SOCKS destination. net/http dials socks5 proxies itself.
	// The URL was validated above, so it parses.
	u, _ := url.Parse(deviceProxy)
	route.use(http.ProxyURL(u), false)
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
