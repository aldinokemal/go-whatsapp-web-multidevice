package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestPostgresReactionReplayWaitsForClockMarker(t *testing.T) {
	repo := newPostgresTestRepository(t)
	at := time.Unix(1788249600, 0)
	removed := domain.Reaction{DeviceID: "a", ChatJID: "chat", MessageID: "m", ReactorJID: "peer", Timestamp: at}
	require.NoError(t, repo.StoreReaction(&removed))

	// Allow marker reads but block the first import's INSERT while it holds
	// the reaction row. The replay starts after the sender clock catches up.
	tx, err := repo.db.Begin()
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.Exec("LOCK TABLE rejected_reaction_clocks IN SHARE MODE")
	require.NoError(t, err)
	var blocker int
	require.NoError(t, tx.QueryRow("SELECT pg_backend_pid()").Scan(&blocker))

	first := removed
	first.Emoji, first.Timestamp = "old", at.Add(-time.Hour)
	first.EmbeddedID, first.EmbeddedSenderMS = "rx", at.Add(time.Minute).UnixMilli()
	replay := first
	replay.Timestamp = time.UnixMilli(first.EmbeddedSenderMS)
	done := make(chan error, 2)
	for _, snapshot := range []domain.Reaction{first, replay} {
		go func() { done <- repo.StoreReaction(&snapshot) }()
		// Observe both waits before releasing the marker insert. A single
		// READ COMMITTED upsert would still see its pre-wait marker snapshot.
		require.Eventually(t, func() bool {
			var pid int
			err := repo.db.QueryRow("SELECT pid FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid))", blocker).Scan(&pid)
			if err != nil {
				return false
			}
			blocker = pid
			return true
		}, 3*time.Second, 10*time.Millisecond)
	}
	require.NoError(t, tx.Commit())
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	got, err := repo.GetReaction(t.Context(), &removed)
	require.NoError(t, err)
	require.Nil(t, got, "a concurrent replay must not restore a removed reaction")
}
