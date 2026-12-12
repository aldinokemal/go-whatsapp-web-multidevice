package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types/events"
)

func TestAppStateHashRecoveryIsBoundedAndDeviceScoped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	completed := make(chan appstate.WAPatchName, 2)
	fetch := func(ctx context.Context, name appstate.WAPatchName) error {
		if ctx.Err() != nil {
			t.Error("recovery inherited the event cancellation")
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("recovery has no deadline")
		}
		completed <- name
		return nil
	}
	evt := &events.AppStateSyncError{Name: appstate.WAPatchRegularLow, Error: fmt.Errorf("patch: %w", appstate.ErrMismatchingLTHash)}
	if !scheduleAppStateRecovery(ctx, "test-primary", evt, fetch) {
		t.Fatal("recovery not scheduled")
	}
	if scheduleAppStateRecovery(ctx, "test-primary", evt, fetch) {
		t.Fatal("duplicate recovery scheduled")
	}
	if !scheduleAppStateRecovery(ctx, "test-standby", evt, fetch) {
		t.Fatal("another device was blocked")
	}
	for i := 0; i < 2; i++ {
		select {
		case name := <-completed:
			if name != appstate.WAPatchRegularLow {
				t.Fatal(name)
			}
		case <-time.After(time.Second):
			t.Fatal("recovery blocked the event handler")
		}
	}
}

func TestAppStateRecoveryDoesNotLoopFullSyncOrOtherErrors(t *testing.T) {
	fetch := func(context.Context, appstate.WAPatchName) error { t.Error("unexpected recovery"); return nil }
	for _, evt := range []*events.AppStateSyncError{nil, {Name: appstate.WAPatchRegularLow, FullSync: true, Error: appstate.ErrMismatchingLTHash}, {Name: appstate.WAPatchRegularLow, Error: errors.New("network unavailable")}} {
		if scheduleAppStateRecovery(context.Background(), "test-skipped", evt, fetch) {
			t.Fatal("unbounded recovery")
		}
	}
	if err := resyncAppState(context.Background(), nil, appstate.WAPatchRegularLow); err == nil {
		t.Fatal("disconnected recovery accepted")
	}
}

func TestBrokenSnapshotRequestsOwnPrimaryAndWaitsForStoredRecovery(t *testing.T) {
	requested, checked := 0, 0
	err := recoverAppState(context.Background(), func() error { return fmt.Errorf("snapshot: %w", appstate.ErrMismatchingLTHash) },
		func() error { requested++; return nil }, func() (uint64, error) {
			checked++
			if checked == 1 {
				return 0, nil
			}
			return 88, nil
		})
	if err != nil || requested != 1 || checked != 2 {
		t.Fatalf("recovery not confirmed: err=%v requests=%d checks=%d", err, requested, checked)
	}
}

func TestPrimaryRecoveryIsNotSentForOtherFailuresAndCannotClaimPendingSuccess(t *testing.T) {
	unexpected := errors.New("network error")
	if err := recoverAppState(context.Background(), func() error { return unexpected },
		func() error { t.Fatal("unrelated failure requested primary"); return nil },
		func() (uint64, error) { t.Fatal("unrelated failure checked state"); return 0, nil }); !errors.Is(err, unexpected) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := recoverAppState(ctx, func() error { return appstate.ErrMismatchingLTHash }, func() error { return nil }, func() (uint64, error) { return 0, nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pending recovery claimed success: %v", err)
	}
}
