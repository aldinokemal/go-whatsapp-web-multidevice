package chatstorage

import (
	"context"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestPostgresScheduleClaimsSkipLockedJobs(t *testing.T) {
	repo := newPostgresTestRepository(t)
	repo.db.SetMaxOpenConns(2)
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, repo.CreateScheduledSend(newScheduledSendFixture("first", "a", "active", now.Add(-time.Minute))))
	require.NoError(t, repo.CreateScheduledSend(newScheduledSendFixture("second", "b", "active", now)))

	expired := newScheduledSendFixture("expired", "a", "running", now.Add(-time.Hour))
	expired.LeaseToken, expired.LeaseUntil = "old", timePointer(now.Add(-time.Minute))
	require.NoError(t, repo.CreateScheduledSend(expired))

	// Another transaction owns both earliest candidates. Neither the initial
	// claim nor the recovery worker may overwrite those leases or wait for them.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tx, err := repo.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.Exec("UPDATE scheduled_sends SET lease_token = 'reserved' WHERE device_id = 'a'")
	require.NoError(t, err)

	job, err := repo.ClaimNextScheduledSend(now, now.Add(time.Minute), "first-lease")
	require.NoError(t, err)
	require.NotNil(t, job)
	require.Equal(t, "second", job.ID)
	for range 2 {
		held, err := repo.SetScheduledSendPendingAttempt(job.ID, job.LeaseToken, "text-msg", nil, now)
		require.NoError(t, err)
		require.True(t, held, "a text retry must match a null poll secret")
	}
	none, err := repo.ClaimNextScheduledSend(now, now.Add(time.Minute), "other")
	require.NoError(t, err)
	require.Nil(t, none)
	recovered, err := repo.ClaimExpiredScheduledSend(now.Add(time.Minute), now.Add(2*time.Minute), "recovered")
	require.NoError(t, err)
	require.NotNil(t, recovered)
	require.Equal(t, "second", recovered.ID)
	require.Equal(t, "text-msg", recovered.PendingMessageID)
	require.NoError(t, tx.Rollback())
}

func TestPostgresScheduleFiltersAndRetryIdentity(t *testing.T) {
	repo := newPostgresTestRepository(t)
	now := time.Now().UTC().Truncate(time.Second)
	job := newScheduledSendFixture("poll", "a", "paused", now)
	job.MessageType, job.Summary = "poll", "Weekly \\ Poll"
	require.NoError(t, repo.CreateScheduledSend(job))
	filter := domain.ScheduledSendFilter{DeviceID: "a", Search: "weekly \\ p", MessageType: "poll", Limit: 1}
	count, err := repo.CountScheduledSends(filter)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	page, err := repo.ListScheduledSends(filter)
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.Equal(t, job.ID, page[0].ID)

	ok, err := repo.SetScheduledSendStatus("a", job.ID, []string{"paused"}, "active", nil)
	require.NoError(t, err)
	require.True(t, ok)
	claimed, err := repo.ClaimNextScheduledSend(now, now.Add(time.Minute), "lease")
	require.NoError(t, err)
	require.NotNil(t, claimed)
	secret := []byte{0, 1, 255}
	ok, err = repo.SetScheduledSendPendingAttempt(job.ID, "lease", "msg", secret, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, repo.RetryScheduledSend(job.ID, "lease", "interrupted", 1, now))
	retry, err := repo.ClaimNextScheduledSend(now, now.Add(time.Minute), "retry")
	require.NoError(t, err)
	require.NotNil(t, retry)
	require.Equal(t, "msg", retry.PendingMessageID)
	require.Equal(t, secret, retry.PendingPollSecret)
	ok, err = repo.SetScheduledSendPendingAttempt(job.ID, "retry", "msg", nil, now)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, repo.CompleteScheduledSend(job.ID, "retry", "completed", "msg", 1, nil))
	stored, err := repo.GetScheduledSend("a", job.ID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Empty(t, stored.PendingMessageID)
	require.Nil(t, stored.PendingPollSecret)
}
