package whatsapp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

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

// refuseConnections is installed as the client's proxy when the device's own
// proxy cannot be applied or loaded.
func refuseConnections(*http.Request) (*url.URL, error) {
	return nil, errDeviceProxyUnavailable
}

// applyProxy routes the client through the device's own proxy when it has one,
// and through WHATSAPP_PROXY otherwise. A device proxy that cannot be applied
// blocks the client's connections rather than letting it connect another way.
func applyProxy(client *whatsmeow.Client, deviceID, deviceProxy string, logger waLog.Logger) {
	if deviceProxy == "" {
		if proxyURL := config.WhatsappProxy; proxyURL != "" {
			if err := client.SetProxyAddress(proxyURL); err != nil {
				// url.Parse errors include the raw URL, so log only its scheme and host.
				reason := err.Error()
				if errors.As(err, new(*url.Error)) {
					reason = utils.FormatProxyParseFailure(proxyURL)
				}
				logger.Errorf("failed to apply WHATSAPP_PROXY for device %s: %s", deviceID, reason)
			} else {
				logger.Infof("applied outbound proxy from WHATSAPP_PROXY for device %s", deviceID)
			}
		}
		return
	}

	err := validations.ValidateDeviceProxy(context.Background(), deviceProxy)
	if err == nil {
		err = client.SetProxyAddress(deviceProxy)
	}
	if err != nil {
		client.SetProxy(refuseConnections)
		logger.Errorf("failed to apply proxy %s for device %s, blocking its connections: %v", redactProxyURL(deviceProxy), deviceID, err)
		return
	}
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

// startupDeviceProxy returns the proxy of the registry slot that owns the
// session InitWaCLI starts with, trying the AD JID before the bare JID.
func startupDeviceProxy(repo domainChatStorage.IChatStorageRepository, device *store.Device) (string, error) {
	if repo == nil || device.ID == nil {
		return "", nil
	}
	for _, jid := range []string{device.ID.String(), device.ID.ToNonAD().String()} {
		record, err := repo.GetDeviceRecordByJID(jid)
		if err != nil {
			return "", err
		}
		if record != nil {
			return deviceProxyURL(repo, record.DeviceID)
		}
	}
	return "", nil
}

// redactProxyURL returns a form of the proxy URL safe for logging: the
// userinfo (and any unparseable URL entirely) is masked so credentials from
// WHATSAPP_PROXY never reach the logs. A parse without a host counts as
// unparseable: "user:pass@host:1080" reads as scheme "user" with the
// credentials left in Opaque, which Redacted would print unchanged.
func redactProxyURL(raw string) string {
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
