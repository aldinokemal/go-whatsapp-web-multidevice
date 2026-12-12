package helpers

import (
	"context"
	"time"

	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/sirupsen/logrus"
)

// Restore paired sessions once. whatsmeow owns reconnects after startup.
func SetAutoConnectAfterBooting(ctx context.Context, service domainApp.IAppUsecase) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Second):
	}
	devices, err := service.FetchDevices(ctx)
	if err != nil || len(devices) == 0 {
		logrus.Warn("auto-connect skipped: no devices available")
		return
	}
	var pending []string
	for _, device := range devices {
		if ctx.Err() != nil {
			return
		}
		if device.JID == "" {
			continue
		}
		if err := service.Reconnect(ctx, device.Device); err != nil {
			logrus.Warnf("auto-connect failed for device %s: %v", device.Device, err)
			pending = append(pending, device.Device)
		} else {
			logrus.Infof("auto-connected device %s", device.Device)
		}
	}
	retryAutoConnect(ctx, service, pending)
}

// After a site power loss this host can start before its resolver and uplink,
// so a single attempt leaves every number offline until someone reconnects it:
// whatsmeow only repairs connections that were up once. Devices that failed
// are retried with backoff for a bounded period.
var (
	autoConnectRetryDelays = []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second, 5 * time.Minute}
	autoConnectRetryFor    = time.Hour
)

func retryAutoConnect(ctx context.Context, service domainApp.IAppUsecase, pending []string) {
	deadline := time.Now().Add(autoConnectRetryFor)
	for attempt := 0; len(pending) > 0; attempt++ {
		if !time.Now().Before(deadline) {
			logrus.Warnf("auto-connect gave up after %s for devices %v", autoConnectRetryFor, pending)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(autoConnectRetryDelays[min(attempt, len(autoConnectRetryDelays)-1)]):
		}
		var still []string
		for _, id := range pending {
			if ctx.Err() != nil {
				return
			}
			// Reconnect drops the current socket first; never touch a device
			// that came up on its own or was reconnected by an operator.
			connected, _, err := service.Status(ctx, id)
			if err != nil {
				logrus.Warnf("auto-connect stopped for device %s: %v", id, err)
				continue
			}
			if connected {
				continue
			}
			if err := service.Reconnect(ctx, id); err != nil {
				logrus.Warnf("auto-connect retry failed for device %s: %v", id, err)
				still = append(still, id)
			} else {
				logrus.Infof("auto-connected device %s after retry", id)
			}
		}
		pending = still
	}
}
