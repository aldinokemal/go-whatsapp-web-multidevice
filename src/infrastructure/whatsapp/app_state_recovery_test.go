package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types/events"
)

func TestAppStateHashRecoveryIsBoundedAndSessionScoped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		recoveries := 0
		fetch := func(ctx context.Context, key appStateKey, fullSync bool) error {
			recoveries++
			require.NoError(t, ctx.Err(), "recovery inherited the event cancellation")
			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			require.Equal(t, appStateRecoveryTimeout, time.Until(deadline))
			require.Equal(t, appstate.WAPatchRegularLow, key.name)
			time.Sleep(time.Second)
			return nil
		}
		start := time.Now()
		evt := &events.AppStateSyncError{Name: appstate.WAPatchRegularLow, Error: fmt.Errorf("patch: %w", appstate.ErrMismatchingLTHash)}
		client := &whatsmeow.Client{}
		require.True(t, scheduleAppStateRecovery(ctx, "slot", client, evt, fetch))
		require.Zero(t, time.Since(start), "recovery must not run on the event handler")
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.False(t, scheduleAppStateRecovery(ctx, "slot", client, evt, fetch), "the cooldown still runs")
		// The same slot after a new pairing.
		require.True(t, scheduleAppStateRecovery(ctx, "slot", &whatsmeow.Client{}, evt, fetch))

		time.Sleep(appStateRecoveryCooldown)
		synctest.Wait()
		require.True(t, scheduleAppStateRecovery(ctx, "slot", client, evt, fetch))
		time.Sleep(appStateRecoveryCooldown + 2*time.Second)
		synctest.Wait()
		require.Equal(t, 3, recoveries)
		appStateRecoverySlots.Range(func(key, _ any) bool {
			t.Errorf("reservation left behind: %v", key)
			return true
		})
	})
}

func TestAppStateRecoveryIgnoresOtherErrors(t *testing.T) {
	fetch := func(context.Context, appStateKey, bool) error { t.Error("unexpected recovery"); return nil }
	for _, evt := range []*events.AppStateSyncError{nil, {Name: appstate.WAPatchRegularLow, FullSync: true, Error: errors.New("network unavailable")}, {Name: appstate.WAPatchRegularLow, Error: errors.New("network unavailable")}} {
		require.False(t, scheduleAppStateRecovery(t.Context(), "slot", nil, evt, fetch))
	}
	require.Error(t, resyncAppState(t.Context(), appStateKey{}, false))
}

func TestBrokenSnapshotWaitsForThePrimarysCollection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := appStateKey{&whatsmeow.Client{}, appstate.WAPatchRegularLow}
		requested := 0
		done := make(chan error, 1)
		go func() {
			done <- recoverAppState(t.Context(), key, false,
				func() error { return fmt.Errorf("snapshot: %w", appstate.ErrMismatchingLTHash) },
				func() error { requested++; return nil })
		}()
		synctest.Wait()
		require.Equal(t, 1, requested)

		// Neither another collection, another session nor an ordinary full sync completes it.
		notifyAppStateRecovered(key.client, &events.AppStateSyncComplete{Name: appstate.WAPatchRegularHigh, Recovery: true})
		notifyAppStateRecovered(&whatsmeow.Client{}, &events.AppStateSyncComplete{Name: key.name, Recovery: true})
		notifyAppStateRecovered(key.client, &events.AppStateSyncComplete{Name: key.name})
		synctest.Wait()
		require.Empty(t, done)

		notifyAppStateRecovered(key.client, &events.AppStateSyncComplete{Name: key.name, Recovery: true})
		require.NoError(t, <-done)
		_, waiting := appStateRecoveryWaiters.Load(key)
		require.False(t, waiting)
	})
}

func TestPrimaryRecoveryIsNotSentForOtherFailuresAndCannotClaimPendingSuccess(t *testing.T) {
	key := appStateKey{&whatsmeow.Client{}, appstate.WAPatchRegularLow}
	unexpected := errors.New("network error")
	err := recoverAppState(t.Context(), key, false, func() error { return unexpected },
		func() error { t.Error("unrelated failure requested primary"); return nil })
	require.ErrorIs(t, err, unexpected)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = recoverAppState(ctx, key, false, func() error { return appstate.ErrMismatchingLTHash }, func() error { return nil })
	require.ErrorIs(t, err, context.Canceled)
}

func TestAppStateRecoveryRetriesAfterFailedPhoneRequest(t *testing.T) {
	for _, initial := range []bool{true, false} {
		t.Run(fmt.Sprintf("initial=%t", initial), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := &whatsmeow.Client{}
				snapshot := &events.AppStateSyncError{Name: appstate.WAPatchRegularLow, FullSync: true, Error: appstate.ErrMismatchingLTHash}
				first := *snapshot
				first.FullSync = initial
				fetches, requests := 0, 0
				var schedule func(*events.AppStateSyncError) bool
				attempt := func(ctx context.Context, key appStateKey, fullSync bool) error {
					return recoverAppState(ctx, key, fullSync, func() error {
						fetches++
						// whatsmeow dispatches the snapshot error before FetchAppState returns.
						if schedule(snapshot) {
							t.Error("recursive recovery")
						}
						return appstate.ErrMismatchingLTHash
					}, func() error { requests++; return whatsmeow.ErrNotConnected })
				}
				schedule = func(evt *events.AppStateSyncError) bool {
					return scheduleAppStateRecovery(t.Context(), "slot", client, evt, attempt)
				}
				require.True(t, schedule(&first))
				synctest.Wait()
				require.Equal(t, 1, requests)
				require.False(t, schedule(snapshot), "cooldown")
				time.Sleep(appStateRecoveryCooldown + time.Second)
				synctest.Wait()
				require.True(t, schedule(snapshot), "next notification after cooldown")
				synctest.Wait()
				require.Equal(t, 2, requests)
				if initial {
					require.Zero(t, fetches)
				} else {
					require.Equal(t, 1, fetches)
				}
				time.Sleep(appStateRecoveryCooldown + time.Second)
			})
		})
	}
}
