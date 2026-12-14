package chatstorage

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBlastPauseSurvivesWriteFailure(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now().UTC()
	createTestBlast(t, r, "a", "account", "one", now, 2)
	createTestBlast(t, r, "b", "account", "sibling", now, 1)
	createTestBlast(t, r, "c", "other", "unrelated", now, 1)
	_, err := r.db.Exec(`CREATE TRIGGER pause_failed BEFORE UPDATE ON blasts
		WHEN NEW.status='paused' BEGIN SELECT RAISE(ABORT,'pause unavailable'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, r.PauseBlastsByAccount("account", "restricted"), "pause unavailable")

	// A candidate selected before the restriction cannot bypass the failed write.
	claimTestBlast(t, r, "a", "one", "early", now, 0)
	due, err := r.DueBlasts(now)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, "unrelated", due[0].ID)
	claimTestBlast(t, r, "c", "unrelated", "ok", now, 2)

	_, err = r.db.Exec("DROP TRIGGER pause_failed")
	require.NoError(t, err)
	due, err = r.DueBlasts(now)
	require.NoError(t, err)
	require.Empty(t, due)
	for slot, id := range map[string]string{"a": "one", "b": "sibling"} {
		job, err := r.GetBlast(slot, id)
		require.NoError(t, err)
		require.Equal(t, "paused", job.Status)
		require.Equal(t, "restricted", job.LastError)
		require.Zero(t, job.Sending)
	}
	ok, err := r.ChangeBlastStatus("a", "one", "resume")
	require.NoError(t, err)
	require.True(t, ok)
	due, err = r.DueBlasts(now)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, "one", due[0].ID)
}

func TestBlastRestrictionCommitsWithOutcome(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now().UTC()
	createTestBlast(t, r, "a", "account", "one", now, 2)
	createTestBlast(t, r, "b", "account", "sibling", now, 1)
	claimTestBlast(t, r, "a", "one", "pinned", now, 2)
	_, err := r.db.Exec(`CREATE TRIGGER finish_failed BEFORE UPDATE ON blasts
		WHEN NEW.failed=1 BEGIN SELECT RAISE(ABORT,'finish unavailable'); END`)
	require.NoError(t, err)
	finish := func() error {
		return r.FinishBlastRecipient("a", "one", "pinned", "restricted", "restricted account", now)
	}
	require.ErrorContains(t, finish(), "finish unavailable")
	job, err := r.GetBlast("a", "one")
	require.NoError(t, err)
	require.Equal(t, "running", job.Status)
	require.Equal(t, 1, job.Sending)
	claimTestBlast(t, r, "b", "sibling", "blocked", now, 0)
	_, err = r.db.Exec("DROP TRIGGER finish_failed")
	require.NoError(t, err)
	require.NoError(t, finish())
	job, err = r.GetBlast("a", "one")
	require.NoError(t, err)
	require.Equal(t, "paused", job.Status)
	require.Equal(t, 1, job.Failed)
	rows, _, err := r.ListBlastRecipients("a", "one", "failed", 1, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "restricted account", rows[0].LastError)
	sibling, err := r.GetBlast("b", "sibling")
	require.NoError(t, err)
	require.Equal(t, "paused", sibling.Status)
	ok, err := r.ChangeBlastStatus("a", "one", "resume")
	require.NoError(t, err)
	require.True(t, ok)
	require.Error(t, finish(), "a stale finish must not reapply the restriction")
	claimTestBlast(t, r, "a", "one", "next", now.Add(2*time.Second), 3)
}
