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

const (
	appStateRecoveryTimeout  = 90 * time.Second
	appStateRecoveryCooldown = 5 * time.Minute
)

// A re-paired slot gets a new client, so its collections are not held back by
// the reservations of the previous session.
type appStateKey struct {
	client *whatsmeow.Client
	name   appstate.WAPatchName
}

var (
	appStateRecoverySlots   sync.Map // appStateKey: reserved until the cooldown ends
	appStateRecoveryWaiters sync.Map // appStateKey: chan struct{}, one per reservation
)

// resyncAppState uses whatsmeow's full-snapshot recovery. Authentication and
// Signal sessions remain intact; full-sync message-side effects stay disabled
// by whatsmeow's normal EmitAppStateEventsOnFullSync setting.
//
// whatsmeow waits for a running fetch without looking at ctx. The time that
// takes counts against ctx, so a late turn ends at once instead of syncing.
func resyncAppState(ctx context.Context, key appStateKey, fullSync bool) error {
	client, name := key.client, key.name
	if client == nil || !client.IsConnected() || !client.IsLoggedIn() {
		return whatsmeow.ErrNotConnected
	}
	return recoverAppState(ctx, key, fullSync,
		func() error { return client.FetchAppState(ctx, name, true, false) },
		func() error {
			_, err := client.SendPeerMessage(ctx, whatsmeow.BuildAppStateRecoveryRequest(name))
			return err
		})
}

func recoverAppState(ctx context.Context, key appStateKey, fullSync bool, fetch func() error, requestPrimary func() error) error {
	// A version-zero fetch already requested a snapshot, including on first login.
	if !fullSync {
		if err := fetch(); !errors.Is(err, appstate.ErrMismatchingLTHash) {
			return err
		}
	}
	// A server snapshot may itself be broken. Ask this account's primary
	// device for the collection through whatsmeow's existing peer protocol.
	// Never send the fatal exception notification, which logs out companions.
	synced := make(chan struct{}, 1)
	appStateRecoveryWaiters.Store(key, synced)
	defer appStateRecoveryWaiters.Delete(key)
	if err := requestPrimary(); err != nil {
		return fmt.Errorf("request app-state collection from primary: %w", err)
	}
	select {
	case <-synced:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for primary app-state recovery: %w", ctx.Err())
	}
}

// notifyAppStateRecovered tells a waiting recovery that the primary's collection
// is stored and applied. The stored version alone does not say so: whatsmeow
// writes it before the rest of the snapshot. An ordinary full sync does not
// count, since its event can come from before the snapshot was found broken.
func notifyAppStateRecovered(client *whatsmeow.Client, evt *events.AppStateSyncComplete) {
	if !evt.Recovery {
		return
	}
	if waiter, ok := appStateRecoveryWaiters.Load(appStateKey{client, evt.Name}); ok {
		select {
		case waiter.(chan struct{}) <- struct{}{}:
		default:
		}
	}
}

func scheduleAppStateRecovery(ctx context.Context, deviceID string, client *whatsmeow.Client, evt *events.AppStateSyncError, recoverState func(context.Context, appStateKey, bool) error) bool {
	if evt == nil || !errors.Is(evt.Error, appstate.ErrMismatchingLTHash) {
		return false
	}
	key := appStateKey{client, evt.Name}
	fullSync := evt.FullSync
	if _, loaded := appStateRecoverySlots.LoadOrStore(key, struct{}{}); loaded {
		return false
	}
	// This event is emitted while whatsmeow holds its app-state lock. Return
	// before attempting the full fetch, and bound repeated failures per device.
	go func() {
		defer time.AfterFunc(appStateRecoveryCooldown, func() { appStateRecoverySlots.Delete(key) })
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), appStateRecoveryTimeout)
		defer cancel()
		if err := recoverState(recovery, key, fullSync); err != nil {
			logrus.Errorf("[APPSTATE] Recovery of %s for device %q failed: %v", key.name, deviceID, err)
			return
		}
		logrus.Infof("[APPSTATE] Recovery of %s for device %q completed", key.name, deviceID)
	}()
	return true
}
