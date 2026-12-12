package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types/events"
)

var appStateRecoverySlots sync.Map

// resyncAppState uses whatsmeow's full-snapshot recovery. Authentication and
// Signal sessions remain intact; full-sync message-side effects stay disabled
// by whatsmeow's normal EmitAppStateEventsOnFullSync setting.
func resyncAppState(ctx context.Context, client *whatsmeow.Client, name appstate.WAPatchName) error {
	if client == nil || !client.IsConnected() || !client.IsLoggedIn() {
		return whatsmeow.ErrNotConnected
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	return recoverAppState(ctx,
		func() error { return client.FetchAppState(ctx, name, true, false) },
		func() error {
			_, err := client.SendPeerMessage(ctx, whatsmeow.BuildAppStateRecoveryRequest(name))
			return err
		},
		func() (uint64, error) {
			version, _, err := client.Store.AppState.GetAppStateVersion(ctx, string(name))
			return version, err
		})
}

func recoverAppState(ctx context.Context, fetch func() error, requestPrimary func() error, version func() (uint64, error)) error {
	err := fetch()
	if !errors.Is(err, appstate.ErrMismatchingLTHash) {
		return err
	}
	// A server snapshot may itself be broken. Ask this account's primary
	// device for the collection through whatsmeow's existing peer protocol.
	// Never send the fatal exception notification, which logs out companions.
	baseline, err := version()
	if err != nil {
		return err
	}
	if err := requestPrimary(); err != nil {
		return fmt.Errorf("request app-state collection from primary: %w", err)
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, err := version()
		if err != nil {
			return err
		}
		if current > baseline {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for primary app-state recovery: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func scheduleAppStateRecovery(ctx context.Context, deviceID string, evt *events.AppStateSyncError, fetch func(context.Context, appstate.WAPatchName) error) bool {
	if evt == nil || evt.FullSync || !errors.Is(evt.Error, appstate.ErrMismatchingLTHash) {
		return false
	}
	key := deviceID + ":" + string(evt.Name)
	if _, loaded := appStateRecoverySlots.LoadOrStore(key, struct{}{}); loaded {
		return false
	}
	// This event is emitted while whatsmeow holds its app-state lock. Return
	// before attempting the full fetch, and bound repeated failures per device.
	go func() {
		defer time.AfterFunc(5*time.Minute, func() { appStateRecoverySlots.Delete(key) })
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		defer cancel()
		if err := fetch(recovery, evt.Name); err != nil {
			logrus.Errorf("[APPSTATE][%s] Full sync of %s failed: %v", deviceID, evt.Name, err)
			return
		}
		logrus.Infof("[APPSTATE][%s] Full sync of %s completed", deviceID, evt.Name)
	}()
	return true
}
