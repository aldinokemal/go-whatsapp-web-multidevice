package chatstorage

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/require"
)

func createTestBlast(t *testing.T, r *SQLiteRepository, slot, account, id string, at time.Time, n int) {
	t.Helper()
	b := domain.Blast{ID: id, DeviceID: slot, Account: account, MessageType: "text", Name: "test", RequestHash: "hash", IntervalSeconds: 2, CreatedAt: at, ScheduledAt: at}
	rows := make([]domain.BlastRecipient, n)
	for i := range rows {
		rows[i] = domain.BlastRecipient{Row: i + 2, Phone: fmt.Sprintf("628000%04d", i), Message: "hello"}
	}
	require.NoError(t, r.CreateBlast(&b, rows))
	require.Equal(t, n, b.Total)
	require.Equal(t, n, b.Pending)
}

func claimTestBlast(t *testing.T, r *SQLiteRepository, slot, id, msg string, now time.Time, wantRow int) {
	t.Helper()
	row, err := r.ClaimBlastRecipient(slot, id, msg, now)
	require.NoError(t, err)
	if wantRow == 0 {
		require.Nil(t, row)
		return
	}
	require.NotNil(t, row)
	require.Equal(t, wantRow, row.Row)
	require.Equal(t, "sending", row.Status)
	require.Equal(t, msg, row.MessageID)
}

func TestReleaseUnsentBlastClaim(t *testing.T) {
	for _, action := range []string{"", "pause", "cancel"} {
		t.Run("during-"+action, func(t *testing.T) {
			r := newTestSQLiteRepository(t)
			now := time.Now().UTC()
			createTestBlast(t, r, "a", "sender", "job", now, 2)
			claimTestBlast(t, r, "a", "job", "m1", now, 2)
			reserved, err := r.ReserveBlastRecipient("a", "job", "m1", "contact")
			require.NoError(t, err)
			require.True(t, reserved)
			if action != "" {
				ok, err := r.ChangeBlastStatus("a", "job", action)
				require.NoError(t, err)
				require.True(t, ok)
			}
			require.Error(t, r.ReleaseBlastRecipient("other", "job", "m1", now, 0))
			require.Error(t, r.ReleaseBlastRecipient("a", "job", "stale", now, time.Hour))
			require.NoError(t, r.ReleaseBlastRecipient("a", "job", "m1", now, 0))
			require.Error(t, r.ReleaseBlastRecipient("a", "job", "m1", now, 0))
			job, err := r.GetBlast("a", "job")
			require.NoError(t, err)
			require.Equal(t, 2, job.Total)
			require.Zero(t, job.Sending)
			rows, total, err := r.ListBlastRecipients("a", "job", "", 10, 0)
			require.NoError(t, err)
			require.Equal(t, 2, total)
			require.Empty(t, rows[0].MessageID)
			if action == "cancel" {
				require.Equal(t, "cancelled", job.Status)
				require.Equal(t, 2, job.Cancelled)
				require.Equal(t, "cancelled", rows[0].Status)
				return
			}
			require.Equal(t, 2, job.Pending)
			require.Equal(t, "pending", rows[0].Status)
			if action == "pause" {
				require.Equal(t, "paused", job.Status)
				claimTestBlast(t, r, "a", "job", "blocked", now, 0)
				_, err = r.ChangeBlastStatus("a", "job", "resume")
				require.NoError(t, err)
			} else {
				require.Equal(t, "queued", job.Status)
			}
			claimTestBlast(t, r, "a", "job", "m2", now, 2)
			reserved, err = r.ReserveBlastRecipient("a", "job", "m2", "contact")
			require.NoError(t, err)
			require.True(t, reserved)
		})
	}
}

func TestBlastReleaseYieldsSlotOnlyBeforeFirstOutcome(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now().UTC()
	createTestBlast(t, r, "a", "acct", "first", now, 1)
	claimTestBlast(t, r, "a", "first", "m1", now, 2)
	// A job scheduled earlier commits after the first claim.
	createTestBlast(t, r, "a", "acct", "late", now.Add(-time.Second), 2)
	require.NoError(t, r.ReleaseBlastRecipient("a", "first", "m1", now, 0))
	claimTestBlast(t, r, "a", "late", "m2", now, 2)
	jobs, total, err := r.ListBlasts("a", "running", 10, 0)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, "late", jobs[0].ID)

	require.NoError(t, r.FinishBlastRecipient("a", "late", "m2", "unknown", "timeout", now))
	now = now.Add(2 * time.Second)
	claimTestBlast(t, r, "a", "late", "m3", now, 3)
	require.NoError(t, r.ReleaseBlastRecipient("a", "late", "m3", now, 0))
	job, err := r.GetBlast("a", "late")
	require.NoError(t, err)
	require.Equal(t, "running", job.Status)
}

func TestBlastPartialCancel(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now()
	createTestBlast(t, r, "a", "sender", "one", now, 20)
	for i := range 10 {
		msg := fmt.Sprint(i)
		claimTestBlast(t, r, "a", "one", msg, now, i+2)
		require.NoError(t, r.FinishBlastRecipient("a", "one", msg, "sent", "", now))
		now = now.Add(2 * time.Second)
	}
	claimTestBlast(t, r, "a", "one", "flight", now, 12)
	require.Error(t, r.FinishBlastRecipient("a", "one", "stale", "sent", "", now))
	require.Error(t, r.FinishBlastRecipient("b", "one", "flight", "sent", "", now))
	require.Error(t, r.FinishBlastRecipient("a", "one", "flight", "pending", "", now))
	ok, err := r.ChangeBlastStatus("a", "one", "cancel")
	require.NoError(t, err)
	require.True(t, ok)
	live, err := r.LiveBlastIDs()
	require.NoError(t, err)
	require.Equal(t, []string{"one"}, live)
	b, err := r.GetBlast("a", "one")
	require.NoError(t, err)
	require.Equal(t, "cancelled", b.Status)
	require.Equal(t, []int{20, 10, 0, 1, 9}, []int{b.Total, b.Sent, b.Pending, b.Sending, b.Cancelled})
	require.NoError(t, r.FinishBlastRecipient("a", "one", "flight", "unknown", "timeout", now))
	claimTestBlast(t, r, "a", "one", "other", now.Add(time.Hour), 0)
	b, err = r.GetBlast("a", "one")
	require.NoError(t, err)
	require.Equal(t, "cancelled", b.Status)
	require.Equal(t, 1, b.Unknown)
	require.Zero(t, b.Sending)
	live, err = r.LiveBlastIDs()
	require.NoError(t, err)
	require.Empty(t, live)
	rows, total, err := r.ListBlastRecipients("a", "one", "sent", 1, 9)
	require.NoError(t, err)
	require.Equal(t, 10, total)
	require.Len(t, rows, 1)
	require.Equal(t, 11, rows[0].Row)
	require.Equal(t, "9", rows[0].MessageID)
	require.True(t, rows[0].SentAt.Equal(now.Add(-2*time.Second)))
	rows, total, err = r.ListBlastRecipients("a", "one", "cancelled", 25, 0)
	require.NoError(t, err)
	require.Equal(t, 9, total)
	require.Len(t, rows, 9)
	require.Nil(t, rows[0].SentAt)
}

func TestBlastQueueAndAccountCooldown(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Date(2026, 11, 22, 10, 0, 0, 999999999, time.FixedZone("WIB", 7*3600))
	createTestBlast(t, r, "a", "acct", "one", now, 1)
	createTestBlast(t, r, "a", "acct", "two", now, 1)
	createTestBlast(t, r, "b", "acct", "sibling", now.Add(time.Second), 1)
	createTestBlast(t, r, "c", "other", "independent", now.Add(time.Second), 1)
	change := func(action string, want bool) {
		t.Helper()
		ok, err := r.ChangeBlastStatus("a", "one", action)
		require.NoError(t, err)
		require.Equal(t, want, ok)
	}
	due := func(at time.Time, want ...string) {
		t.Helper()
		blasts, err := r.DueBlasts(at)
		require.NoError(t, err)
		var got []string
		for _, b := range blasts {
			got = append(got, b.ID)
		}
		require.Equal(t, want, got)
	}
	due(now.Add(-time.Nanosecond))
	change("pause", true)
	change("pause", false)
	due(now)
	claimTestBlast(t, r, "a", "two", "early", now, 0)
	change("resume", true)
	due(now, "one")
	claimTestBlast(t, r, "a", "one", "msg", now, 2)
	end := now.Add(time.Second)
	due(end, "independent")
	claimTestBlast(t, r, "b", "sibling", "busy", end, 0)
	require.NoError(t, r.FinishBlastRecipient("a", "one", "msg", "failed", "error", end))
	change("resume", false)
	b, err := r.GetBlast("a", "one")
	require.NoError(t, err)
	require.Equal(t, "completed", b.Status)
	require.Equal(t, 1, b.Failed)
	require.Equal(t, "error", b.LastError)
	require.True(t, b.ScheduledAt.Equal(now))
	next := end.Add(2 * time.Second)
	due(next.Add(-time.Nanosecond), "independent")
	claimTestBlast(t, r, "a", "two", "early", next.Add(-time.Nanosecond), 0)
	due(next, "two", "independent", "sibling")
	claimTestBlast(t, r, "b", "sibling", "ok", next, 2)
	require.NoError(t, r.PauseBlastsByAccount("acct", "restricted"))
	require.NoError(t, r.FinishBlastRecipient("b", "sibling", "ok", "sent", "", next))
	due(next.Add(time.Hour), "independent")
	b, err = r.GetBlast("a", "two")
	require.NoError(t, err)
	require.Equal(t, "paused", b.Status)
	require.Equal(t, "restricted", b.LastError)
}

func TestBlastStartedQueueKeepsSlot(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now().UTC()
	createTestBlast(t, r, "a", "acct", "started", now, 2)
	claimTestBlast(t, r, "a", "started", "first", now, 2)
	require.NoError(t, r.FinishBlastRecipient("a", "started", "first", "failed", "error", now))

	// Another creation began earlier but committed after dispatch started.
	createTestBlast(t, r, "a", "acct", "late", now.Add(-time.Second), 1)
	now = now.Add(2 * time.Second)
	for _, action := range []string{"", "pause", "resume"} {
		if action != "" {
			ok, err := r.ChangeBlastStatus("a", "started", action)
			require.NoError(t, err)
			require.True(t, ok)
		}
		jobs, err := r.DueBlasts(now)
		require.NoError(t, err)
		if action == "pause" {
			require.Empty(t, jobs)
		} else {
			require.Len(t, jobs, 1)
			require.Equal(t, "started", jobs[0].ID)
		}
		claimTestBlast(t, r, "a", "late", "preempt", now, 0)
	}
	claimTestBlast(t, r, "a", "started", "second", now, 3)
	require.NoError(t, r.FinishBlastRecipient("a", "started", "second", "sent", "", now))
	claimTestBlast(t, r, "a", "late", "ready", now.Add(2*time.Second), 2)
}

func TestBlastRecovery(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now().UTC()
	for _, id := range []string{"paused", "cancelled", "last", "running"} {
		n := 2
		if id == "last" {
			n = 1
		}
		createTestBlast(t, r, id, id, id, now, n)
		claimTestBlast(t, r, id, id, "msg", now, 2)
		if id == "paused" || id == "cancelled" {
			ok, err := r.ChangeBlastStatus(id, id, map[string]string{"paused": "pause", "cancelled": "cancel"}[id])
			require.NoError(t, err)
			require.True(t, ok)
		}
	}
	require.NoError(t, r.RecoverBlasts(now))
	require.NoError(t, r.RecoverBlasts(now.Add(time.Second)))
	for id, status := range map[string]string{"paused": "paused", "cancelled": "cancelled", "last": "completed", "running": "running"} {
		b, err := r.GetBlast(id, id)
		require.NoError(t, err)
		require.Equal(t, status, b.Status)
		require.Equal(t, 1, b.Unknown)
		require.Zero(t, b.Sending)
		rows, total, err := r.ListBlastRecipients(id, id, "unknown", 10, 0)
		require.NoError(t, err)
		require.Equal(t, 1, total)
		require.Equal(t, "msg", rows[0].MessageID)
		require.Nil(t, rows[0].SentAt)
	}
	claimTestBlast(t, r, "running", "running", "early", now.Add(time.Second), 0)
	claimTestBlast(t, r, "running", "running", "ok", now.Add(2*time.Second), 3)
}

func TestBlastIsolationAndPurge(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now()
	b := domain.Blast{ID: "bad", DeviceID: "a", Account: "acct", IntervalSeconds: 2}
	require.Error(t, r.CreateBlast(&b, []domain.BlastRecipient{{Row: 2, Phone: "1"}, {Row: 2, Phone: "2"}}))
	createTestBlast(t, r, "a", "acct", "one", now, 1)
	createTestBlast(t, r, "a", "acct", "two", now.Add(time.Hour), 1)
	createTestBlast(t, r, "b", "acct", "three", now, 1)
	ok, err := r.ChangeBlastStatus("b", "one", "cancel")
	require.NoError(t, err)
	require.False(t, ok)
	got, err := r.GetBlast("b", "one")
	require.NoError(t, err)
	require.Nil(t, got)
	rows, total, err := r.ListBlastRecipients("b", "one", "", 10, 0)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, rows)
	jobs, total, err := r.ListBlasts("a", "queued", 1, 1)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, jobs, 1)
	require.Equal(t, "one", jobs[0].ID)
	require.NoError(t, r.PurgeDeviceData("a", "acct"))
	jobs, total, err = r.ListBlasts("a", "", 10, 0)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, jobs)
	count, err := r.getCount("SELECT count(*) FROM blast_recipients")
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	claimTestBlast(t, r, "b", "three", "msg", now, 2)
}

func TestBlastPurgeRetainsSiblingCooldown(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now().UTC()
	createTestBlast(t, r, "a", "acct", "one", now, 1)
	createTestBlast(t, r, "b", "acct", "sibling", now, 1)
	claimTestBlast(t, r, "a", "one", "msg", now, 2)
	require.NoError(t, r.FinishBlastRecipient("a", "one", "msg", "sent", "", now))
	require.NoError(t, r.PurgeDeviceData("a", "acct"))
	claimTestBlast(t, r, "b", "sibling", "early", now.Add(time.Second), 0)
	claimTestBlast(t, r, "b", "sibling", "ready", now.Add(2*time.Second), 2)
}

func TestBlastConcurrentClaimsAndCancel(t *testing.T) {
	db, err := sql.Open(sqlite.DriverName, sqlite.FormatChatStorageURI(filepath.Join(t.TempDir(), "storage.db"), true, true))
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(4)
	r := &SQLiteRepository{db: db}
	require.NoError(t, r.InitializeSchema())
	now := time.Now()
	createTestBlast(t, r, "a", "acct", "one", now, 20)
	start := make(chan struct{})
	done := make(chan error, 9)
	for i := range 8 {
		go func() {
			<-start
			_, err := r.ClaimBlastRecipient("a", "one", fmt.Sprint(i), now)
			done <- err
		}()
	}
	go func() {
		<-start
		_, err := r.ChangeBlastStatus("a", "one", "cancel")
		done <- err
	}()
	close(start)
	for range 9 {
		require.NoError(t, <-done)
	}
	b, err := r.GetBlast("a", "one")
	require.NoError(t, err)
	require.Equal(t, "cancelled", b.Status)
	require.Zero(t, b.Pending)
	require.LessOrEqual(t, b.Sending, 1)
	require.Equal(t, 20, b.Sending+b.Cancelled)
	_, n, err := r.ListBlastRecipients("a", "one", "sending", 10, 0)
	require.NoError(t, err)
	require.Equal(t, b.Sending, n)
}

func TestBlastPurgeBeforeSiblingEnqueue(t *testing.T) {
	for _, registered := range []bool{true, false} {
		t.Run(fmt.Sprintf("sibling_registered=%t", registered), func(t *testing.T) {
			r := newTestSQLiteRepository(t)
			now := time.Now().UTC()
			if registered {
				require.NoError(t, r.SaveDeviceRecord(&domain.DeviceRecord{DeviceID: "b", JID: "acct"}))
			}
			createTestBlast(t, r, "a", "acct", "one", now, 1)
			claimTestBlast(t, r, "a", "one", "msg", now, 2)
			require.NoError(t, r.FinishBlastRecipient("a", "one", "msg", "sent", "", now))
			require.NoError(t, r.PurgeDeviceData("a", "acct"))
			createTestBlast(t, r, "b", "acct", "two", now.Add(time.Second), 1)
			claimTestBlast(t, r, "b", "two", "early", now.Add(2*time.Second-time.Nanosecond), 0)
			claimTestBlast(t, r, "b", "two", "ready", now.Add(2*time.Second), 2)
		})
	}
}

func TestPacedBlastRelease(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now().UTC()
	createTestBlast(t, r, "a", "acct", "one", now, 1)
	claimTestBlast(t, r, "a", "one", "msg", now, 2)

	// A failed cooldown write must leave the original claim intact for retry.
	_, err := r.db.Exec(`CREATE TRIGGER fail_cooldown BEFORE INSERT ON blast_cooldowns
		BEGIN SELECT RAISE(ABORT, 'simulated write failure'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, r.ReleaseBlastRecipient("a", "one", "msg", now, time.Hour), "simulated write failure")
	_, err = r.db.Exec("DROP TRIGGER fail_cooldown")
	require.NoError(t, err)
	require.NoError(t, r.ReleaseBlastRecipient("a", "one", "msg", now, time.Hour))
	require.NoError(t, r.RecoverBlasts(now))
	claimTestBlast(t, r, "a", "one", "early", now.Add(time.Hour-time.Nanosecond), 0)
	claimTestBlast(t, r, "a", "one", "retry", now.Add(time.Hour), 2)

	// A retry cannot shorten a later account deadline.
	_, err = r.db.Exec("UPDATE blast_cooldowns SET next_at=? WHERE account='acct'", formatMessageTime(now.Add(2*time.Hour)))
	require.NoError(t, err)
	require.NoError(t, r.ReleaseBlastRecipient("a", "one", "retry", now.Add(time.Hour), time.Minute))
	claimTestBlast(t, r, "a", "one", "too-early", now.Add(2*time.Hour-time.Nanosecond), 0)
	claimTestBlast(t, r, "a", "one", "later", now.Add(2*time.Hour), 2)
}
