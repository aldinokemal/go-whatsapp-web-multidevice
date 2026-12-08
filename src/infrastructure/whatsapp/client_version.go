package whatsapp

import (
	"context"
	"net/http"
	"time"

	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
)

// clientVersionHTTPTimeout bounds the version lookup so a slow or unreachable
// web.whatsapp.com cannot delay startup indefinitely.
const clientVersionHTTPTimeout = 10 * time.Second

var clientVersionHTTPClient = &http.Client{Timeout: clientVersionHTTPTimeout}

// getLatestClientVersion is a package variable so tests can replace the network
// call with a fixed version.
var getLatestClientVersion = func(ctx context.Context) (store.WAVersionContainer, error) {
	version, err := whatsmeow.GetLatestVersion(ctx, clientVersionHTTPClient)
	if err != nil {
		return store.WAVersionContainer{}, err
	}
	return *version, nil
}

// SyncClientVersion replaces the WhatsApp Web client version embedded in the
// whatsmeow build with the one web.whatsapp.com currently advertises, but only
// when that one is newer.
//
// WhatsApp rejects outdated clients with a 405 handshake failure
// (err-client-outdated), and the embedded version goes stale as soon as the
// binary is a few weeks old. Advertising a newer version recovers the
// connection without a rebuild, but it cannot replace a dependency upgrade:
// protocol changes still require a newer whatsmeow.
func SyncClientVersion(ctx context.Context) (previous, current store.WAVersionContainer, updated bool, err error) {
	previous = store.GetWAVersion()
	latest, err := getLatestClientVersion(ctx)
	if err != nil {
		return previous, previous, false, err
	}
	if !previous.LessThan(latest) {
		return previous, previous, false, nil
	}
	store.SetWAVersion(latest)
	return previous, latest, true, nil
}

// StartClientVersionSync syncs the client version once, before any client
// connects, and then keeps it fresh in the background so a long-running process
// recovers from a WhatsApp-side version bump without a restart.
func StartClientVersionSync(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 6 * time.Hour
	}

	syncOnce := func() {
		previous, current, updated, err := SyncClientVersion(ctx)
		switch {
		case err != nil:
			logrus.WithError(err).Warn("failed to refresh the WhatsApp Web client version; keeping the one embedded in this build")
		case updated:
			logrus.Warnf("WhatsApp Web client version updated from %s to %s; keep GOWA up to date because protocol changes may still require a newer whatsmeow", previous, current)
		default:
			logrus.Debugf("WhatsApp Web client version %s is current", current)
		}
	}

	syncOnce()

	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				syncOnce()
			case <-ctx.Done():
				return
			}
		}
	}()
}
