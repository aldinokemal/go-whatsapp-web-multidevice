package whatsapp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/store"
)

// withClientVersion pins the embedded and fetched client versions for a test and
// restores the process-wide state afterwards.
func withClientVersion(t *testing.T, embedded, fetched store.WAVersionContainer, fetchErr error) {
	t.Helper()

	originalVersion := store.GetWAVersion()
	originalFetcher := getLatestClientVersion
	store.SetWAVersion(embedded)
	getLatestClientVersion = func(context.Context) (store.WAVersionContainer, error) {
		return fetched, fetchErr
	}
	t.Cleanup(func() {
		store.SetWAVersion(originalVersion)
		getLatestClientVersion = originalFetcher
	})
}

func TestSyncClientVersionAppliesNewerVersion(t *testing.T) {
	embedded := store.WAVersionContainer{2, 3000, 1044834443}
	latest := store.WAVersionContainer{2, 3000, 1054751086}
	withClientVersion(t, embedded, latest, nil)

	previous, current, updated, err := SyncClientVersion(context.Background())

	require.NoError(t, err)
	require.True(t, updated)
	require.Equal(t, embedded, previous)
	require.Equal(t, latest, current)
	require.Equal(t, latest, store.GetWAVersion())
}

func TestSyncClientVersionKeepsCurrentVersionWhenNotNewer(t *testing.T) {
	embedded := store.WAVersionContainer{2, 3000, 1054751086}

	tests := []struct {
		name    string
		fetched store.WAVersionContainer
	}{
		{name: "same version", fetched: embedded},
		{name: "older version", fetched: store.WAVersionContainer{2, 3000, 1044834443}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withClientVersion(t, embedded, tt.fetched, nil)

			previous, current, updated, err := SyncClientVersion(context.Background())

			require.NoError(t, err)
			require.False(t, updated)
			require.Equal(t, embedded, previous)
			require.Equal(t, embedded, current)
			require.Equal(t, embedded, store.GetWAVersion())
		})
	}
}

func TestSyncClientVersionKeepsCurrentVersionOnFetchError(t *testing.T) {
	embedded := store.WAVersionContainer{2, 3000, 1044834443}
	fetchErr := errors.New("web.whatsapp.com unreachable")
	withClientVersion(t, embedded, store.WAVersionContainer{}, fetchErr)

	previous, current, updated, err := SyncClientVersion(context.Background())

	require.ErrorIs(t, err, fetchErr)
	require.False(t, updated)
	require.Equal(t, embedded, previous)
	require.Equal(t, embedded, current)
	require.Equal(t, embedded, store.GetWAVersion())
}

func TestStartClientVersionSyncSyncsBeforeTicking(t *testing.T) {
	embedded := store.WAVersionContainer{2, 3000, 1044834443}
	latest := store.WAVersionContainer{2, 3000, 1054751086}
	withClientVersion(t, embedded, latest, nil)

	// A cancelled context stops the background loop; the initial sync still runs.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	StartClientVersionSync(ctx, time.Hour)

	require.Equal(t, latest, store.GetWAVersion())
}
