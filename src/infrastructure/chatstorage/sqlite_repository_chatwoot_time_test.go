package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestChatwootQueueClockMigration(t *testing.T) {
	r := legacyMessageTimeRepository(t)
	for i, m := range r.getMigrations()[54:57] {
		require.NoError(t, r.runMigration(m, 55+i))
	}
	due := time.Date(2026, 12, 1, 5, 0, 0, 20, time.UTC)
	const mattn = "2026-12-01 12:00:00.00000002+07:00"
	const modernc = "2026-12-01 00:00:00.00000002 -0500 EST m=+1.23"
	const oldLease = "2026-12-01 12:01:00.00000002+07:00"
	insert := func(id string, next, created, updated, lease any) {
		t.Helper()
		_, err := r.db.Exec(`INSERT INTO chatwoot_forward_queue
			(device_id,event_name,wa_message_id,payload_json,next_attempt_at,created_at,updated_at,lease_until)
			VALUES ('account','message',?,'{"rest_send_slot":"account"}',?,?,?,?)`, id, next, created, updated, lease)
		require.NoError(t, err)
	}
	insert("pending", mattn, modernc, mattn, nil)
	insert("leased", modernc, mattn, modernc, oldLease)
	insert("invalid", "bad date", "bad date", nil, "unknown lease")

	// Failure after the first rewrite must keep the old data and version.
	_, err := r.db.Exec(`CREATE TRIGGER fail_queue_clock BEFORE UPDATE ON chatwoot_forward_queue
		WHEN OLD.wa_message_id='leased' BEGIN SELECT RAISE(ABORT, 'simulated error'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, r.InitializeSchema(), "simulated error")
	version, err := r.getSchemaVersion()
	require.NoError(t, err)
	require.Equal(t, 57, version)
	var raw string
	require.NoError(t, r.db.QueryRow("SELECT CAST(next_attempt_at AS TEXT) FROM chatwoot_forward_queue WHERE wa_message_id='pending'").Scan(&raw))
	require.Equal(t, mattn, raw)
	_, err = r.db.Exec("DROP TRIGGER fail_queue_clock")
	require.NoError(t, err)
	started := time.Now().UTC()
	require.NoError(t, r.InitializeSchema())
	require.NoError(t, r.InitializeSchema())

	// Check the damaged clock independently of the fixed fixture's calendar.
	var created, heldUntil time.Time
	var attempts int
	require.NoError(t, r.db.QueryRow("SELECT created_at, lease_until, attempts FROM chatwoot_forward_queue WHERE wa_message_id='invalid'").Scan(&created, &heldUntil, &attempts))
	require.True(t, created.Equal(time.Unix(0, 0)), "retry searches the complete history")
	require.GreaterOrEqual(t, attempts, 1)
	require.False(t, heldUntil.Before(started.Add(10*time.Minute)), "an unknown lease must not release immediately")
	_, err = r.db.Exec("DELETE FROM chatwoot_forward_queue WHERE wa_message_id='invalid'")
	require.NoError(t, err)

	first, err := r.ClaimNextChatwootForwardEvent(due, due.Add(time.Second))
	require.NoError(t, err)
	require.NotNil(t, first)
	require.Equal(t, "pending", first.WhatsAppMessageID)
	require.True(t, first.CreatedAt.Equal(due))
	require.NoError(t, r.MarkChatwootForwardEventDone(first.ID, due.Add(time.Second)))
	remaining, err := r.ClaimNextChatwootForwardEvent(due.Add(time.Second), due.Add(time.Minute))
	require.NoError(t, err)
	require.Nil(t, remaining)
	remaining, err = r.ClaimNextChatwootForwardEvent(due.Add(time.Minute), due.Add(2*time.Minute))
	require.NoError(t, err)
	require.NotNil(t, remaining)
	require.Equal(t, "leased", remaining.WhatsAppMessageID)
	require.Equal(t, 1, remaining.Attempts)
}

func TestChatwootQueueDeadlineAcrossWorkerTimeZones(t *testing.T) {
	r := newTestSQLiteRepository(t)
	west := time.FixedZone("EST", -5*3600)
	east := time.FixedZone("WIB", 7*3600)
	due := time.Date(2026, 12, 1, 5, 0, 0, 20, time.UTC)
	e := &domain.ChatwootForwardEvent{DeviceID: "dev", EventName: "message", WhatsAppMessageID: "now", PayloadJSON: "{}", NextAttemptAt: due.In(east)}
	require.NoError(t, r.EnqueueChatwootForwardEvent(e))
	lease := due.Add(time.Minute)
	job, err := r.ClaimNextChatwootForwardEvent(due.In(west), lease.In(east))
	require.NoError(t, err)
	require.NotNil(t, job, "the UTC instant is already due")
	require.NoError(t, r.MarkChatwootForwardEventFailed(job.ID, lease.In(west), "offline", due.Add(time.Hour).In(west)))
	job, err = r.ClaimNextChatwootForwardEvent(due.In(east), lease)
	require.NoError(t, err)
	require.Nil(t, job, "the retry is still an hour away")
}
