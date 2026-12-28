package helpers

import (
	"context"
	"time"

	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/sirupsen/logrus"
)

// Restore paired sessions once. Later retries belong to whatsmeow and the
// device manager's reconnect watchdog.
func SetAutoConnectAfterBooting(ctx context.Context, service domainApp.IAppUsecase) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Second):
	}
	devices, err := service.FetchDevices(ctx)
	if err != nil {
		logrus.Warnf("auto-connect skipped: failed to fetch devices: %v", err)
		return
	}
	if len(devices) == 0 {
		logrus.Info("auto-connect skipped: no devices available")
		return
	}
	for _, device := range devices {
		if ctx.Err() != nil {
			return
		}
		if device.JID == "" {
			continue
		}
		if err := service.Reconnect(ctx, device.Device); err != nil {
			logrus.Warnf("auto-connect failed for device %s: %v", device.Device, err)
		} else {
			logrus.Infof("auto-connected device %s", device.Device)
		}
	}
}
