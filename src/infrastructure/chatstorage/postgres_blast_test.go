package chatstorage

import (
	"strings"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestPostgresBlastCopyAndRecovery(t *testing.T) {
	r := newPostgresTestRepository(t)
	now := time.Date(2026, 12, 14, 0, 0, 0, 999999999, time.UTC)
	job := domain.Blast{ID: "job", DeviceID: "a", Account: "sender", MessageType: "text", IntervalSeconds: 2, CreatedAt: now}
	// Exercise COPY escaping and a failure after lib/pq has flushed a buffer.
	message := strings.Repeat("Hello\t🌍\n\\N\\.\r", 2000)
	rows := []domain.BlastRecipient{
		{Row: 2, Phone: "12025550101", Message: message},
		{Row: 3, Phone: "12025550102", Message: message},
		{Row: 4, Phone: "12025550103", Message: message},
	}
	require.Error(t, r.CreateBlast(&job, append(rows, rows[0])))
	require.NoError(t, r.CreateBlast(&job, rows), "a failed COPY must roll back the entire campaign")
	due, err := r.DueBlasts(now.Add(-time.Nanosecond))
	require.NoError(t, err)
	require.Empty(t, due)
	claimTestBlast(t, r, "a", job.ID, "m1", now, 2)
	ok, err := r.ReserveBlastRecipient("a", job.ID, "m1", "destination")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, r.RecoverBlasts(now))
	next := now.Add(2 * time.Second)
	claimTestBlast(t, r, "a", job.ID, "early", next.Add(-time.Nanosecond), 0)
	claimTestBlast(t, r, "a", job.ID, "m2", next, 3)
	ok, err = r.ReserveBlastRecipient("a", job.ID, "m2", "destination")
	require.NoError(t, err)
	require.False(t, ok, "an uncertain send retains its reservation")
	require.NoError(t, r.FinishBlastRecipient("a", job.ID, "m2", "failed", "duplicate", next))
	next = next.Add(2 * time.Second)
	claimTestBlast(t, r, "a", job.ID, "m3", next, 4)
	require.NoError(t, r.FinishBlastRecipient("a", job.ID, "m3", "sent", "", next))
	jobs, total, err := r.ListBlasts("a", "completed", 10, 0)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, jobs, 1)
	require.Equal(t, []int{1, 1, 1}, []int{jobs[0].Unknown, jobs[0].Failed, jobs[0].Sent})
	got, total, err := r.ListBlastRecipients("a", job.ID, "", 10, 0)
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, got, 3)
	require.Nil(t, got[0].SentAt)
	require.Equal(t, message, got[2].Message)
	require.NotNil(t, got[2].SentAt)
	require.True(t, got[2].SentAt.Equal(next))
}

func TestPostgresBlastSiblingClaims(t *testing.T) {
	r := newPostgresTestRepository(t)
	now := time.Now().UTC()
	for _, id := range []string{"a", "b"} {
		createTestBlast(t, r, id, "sender", id, now, 2)
	}
	type result struct {
		id  string
		row *domain.BlastRecipient
		err error
	}
	start, done := make(chan struct{}), make(chan result, 2)
	for _, id := range []string{"a", "b"} {
		go func() {
			<-start
			row, err := r.ClaimBlastRecipient(id, id, "m1", now)
			done <- result{id, row, err}
		}()
	}
	close(start)
	winner, sibling := <-done, <-done
	require.NoError(t, winner.err)
	require.NoError(t, sibling.err)
	if winner.row == nil {
		winner, sibling = sibling, winner
	}
	require.NotNil(t, winner.row)
	require.Nil(t, sibling.row)
	require.NoError(t, r.FinishBlastRecipient(winner.id, winner.id, "m1", "restricted", "paused", now))
	for _, id := range []string{"a", "b"} {
		job, err := r.GetBlast(id, id)
		require.NoError(t, err)
		require.Equal(t, "paused", job.Status)
	}
	id := sibling.id
	_, err := r.ChangeBlastStatus(id, id, "resume")
	require.NoError(t, err)
	claimTestBlast(t, r, id, id, "early", now.Add(time.Second), 0)
	claimTestBlast(t, r, id, id, "m2", now.Add(2*time.Second), 2)
	_, err = r.ChangeBlastStatus(id, id, "cancel")
	require.NoError(t, err)
	require.NoError(t, r.ReleaseBlastRecipient(id, id, "m2", now.Add(2*time.Second), time.Hour))
	job, err := r.GetBlast(id, id)
	require.NoError(t, err)
	require.Equal(t, 2, job.Cancelled)
	require.Zero(t, job.Sending)

	// Cancellation does not lift the account's cooldown for its other slot.
	_, err = r.ChangeBlastStatus(winner.id, winner.id, "resume")
	require.NoError(t, err)
	until := now.Add(2*time.Second + time.Hour)
	claimTestBlast(t, r, winner.id, winner.id, "early", until.Add(-time.Nanosecond), 0)
	claimTestBlast(t, r, winner.id, winner.id, "m3", until, 3)
}
