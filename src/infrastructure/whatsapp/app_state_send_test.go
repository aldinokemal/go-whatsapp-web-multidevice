package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
)

const appStateRoundTrip = time.Second

type appStateCollection struct {
	account string
	name    appstate.WAPatchName
}

// appStateServer keeps WhatsApp's version of each collection next to the
// session's. Like WhatsApp, it rejects a patch built on an older version.
type appStateServer struct {
	mu              sync.Mutex
	server, session map[appStateCollection]int
	sent, fetched   int
}

// stubAppStateServer replaces the WhatsApp calls behind SendAppState.
func stubAppStateServer(t *testing.T) *appStateServer {
	t.Helper()
	state := &appStateServer{server: map[appStateCollection]int{}, session: map[appStateCollection]int{}}
	appStateTurns.Clear() // synctest channels belong to one bubble
	oldSend, oldFetch := sendAppStatePatch, fetchAppStateChanges
	t.Cleanup(func() { sendAppStatePatch, fetchAppStateChanges = oldSend, oldFetch })
	sendAppStatePatch = func(ctx context.Context, client *whatsmeow.Client, patch appstate.PatchInfo) error {
		collection := appStateCollection{StorageDeviceID(ctx, client), patch.Type}
		state.mu.Lock()
		state.sent++
		base := state.session[collection]
		state.mu.Unlock()
		time.Sleep(appStateRoundTrip)
		state.mu.Lock()
		defer state.mu.Unlock()
		if base != state.server[collection] {
			return fmt.Errorf("%w (%s): conflict", whatsmeow.ErrAppStateUpdate, patch.Type)
		}
		state.server[collection]++
		state.session[collection] = state.server[collection]
		return nil
	}
	fetchAppStateChanges = func(ctx context.Context, client *whatsmeow.Client, name appstate.WAPatchName) error {
		collection := appStateCollection{StorageDeviceID(ctx, client), name}
		state.mu.Lock()
		defer state.mu.Unlock()
		state.fetched++
		state.session[collection] = state.server[collection]
		return nil
	}
	return state
}

func appStateAccount(jid string) context.Context {
	return ContextWithDevice(context.Background(), NewDeviceInstance(jid, nil, nil))
}

func TestSendAppStateSerializesOneAccountsCollection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := stubAppStateServer(t)
		ctx := appStateAccount("628801@s.whatsapp.net")
		errs := make([]error, 6)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Go(func() {
				errs[i] = SendAppState(ctx, nil, appstate.PatchInfo{Type: appstate.WAPatchRegularHigh})
			})
		}
		wg.Wait()
		require.NoError(t, errors.Join(errs...))
		require.Equal(t, len(errs), state.sent, "no patch was built on an outdated version")
		require.Zero(t, state.fetched)
	})
}

func TestSendAppStateDoesNotWaitForOtherCollectionsOrAccounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stubAppStateServer(t)
		start := time.Now()
		var wg sync.WaitGroup
		for _, send := range []struct {
			account    string
			collection appstate.WAPatchName
		}{
			{"628802@s.whatsapp.net", appstate.WAPatchRegularHigh},
			{"628802@s.whatsapp.net", appstate.WAPatchRegularLow},
			{"628803@s.whatsapp.net", appstate.WAPatchRegularHigh},
		} {
			wg.Go(func() {
				require.NoError(t, SendAppState(appStateAccount(send.account), nil, appstate.PatchInfo{Type: send.collection}))
			})
		}
		wg.Wait()
		require.Equal(t, appStateRoundTrip, time.Since(start))
	})
}

func TestSendAppStateResendsOnceAfterConflict(t *testing.T) {
	collection := appStateCollection{"628804@s.whatsapp.net", appstate.WAPatchRegularLow}
	ctx := appStateAccount(collection.account)
	patch := appstate.PatchInfo{Type: collection.name}

	t.Run("a change from the phone is fetched before the resend", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			state := stubAppStateServer(t)
			state.server[collection]++
			require.NoError(t, SendAppState(ctx, nil, patch))
			require.Equal(t, 2, state.sent)
			require.Equal(t, 1, state.fetched)
		})
	})

	t.Run("a second rejection is returned", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			state := stubAppStateServer(t)
			state.server[collection]++
			fetchAppStateChanges = func(context.Context, *whatsmeow.Client, appstate.WAPatchName) error { return nil }
			require.ErrorIs(t, SendAppState(ctx, nil, patch), whatsmeow.ErrAppStateUpdate)
			require.Equal(t, 2, state.sent)
		})
	})

	t.Run("a failed fetch keeps the rejection", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			state := stubAppStateServer(t)
			state.server[collection]++
			offline := errors.New("offline")
			fetchAppStateChanges = func(context.Context, *whatsmeow.Client, appstate.WAPatchName) error { return offline }
			err := SendAppState(ctx, nil, patch)
			require.ErrorIs(t, err, whatsmeow.ErrAppStateUpdate)
			require.ErrorIs(t, err, offline)
			require.Equal(t, 1, state.sent)
		})
	})

	t.Run("other errors are not resent", func(t *testing.T) {
		state := stubAppStateServer(t)
		sends, offline := 0, errors.New("offline")
		sendAppStatePatch = func(context.Context, *whatsmeow.Client, appstate.PatchInfo) error {
			sends++
			return offline
		}
		require.ErrorIs(t, SendAppState(ctx, nil, patch), offline)
		require.Equal(t, 1, sends)
		require.Zero(t, state.fetched)
	})
}

func TestSendAppStateStopsWaitingWhenTheRequestEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := stubAppStateServer(t)
		ctx := appStateAccount("628805@s.whatsapp.net")
		patch := appstate.PatchInfo{Type: appstate.WAPatchRegularHigh}
		first := make(chan error, 1)
		go func() { first <- SendAppState(ctx, nil, patch) }()
		synctest.Wait()

		waiting, cancel := context.WithTimeout(ctx, appStateRoundTrip/2)
		defer cancel()
		require.ErrorIs(t, SendAppState(waiting, nil, patch), context.DeadlineExceeded)
		require.NoError(t, <-first)
		require.Equal(t, 1, state.sent)
		require.NoError(t, SendAppState(ctx, nil, patch), "the turn is free again")
	})
}
