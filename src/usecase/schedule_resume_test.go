package usecase

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

func TestScheduledRESTSendWithChatwootMirror(t *testing.T) {
	enabled, forward, events := config.ChatwootEnabled, config.ChatwootForwardRESTSends, config.ChatwootEvents
	t.Cleanup(func() {
		config.ChatwootEnabled, config.ChatwootForwardRESTSends, config.ChatwootEvents = enabled, forward, events
	})
	config.ChatwootEnabled, config.ChatwootForwardRESTSends, config.ChatwootEvents = true, true, []string{"message"}

	scheduler, repo := newScheduleTestService(t, nil)
	scheduler.manager = whatsapp.NewDeviceManager(nil, nil, nil)
	slot, _ := whatsapp.DeviceFromContext(scheduleTestContext())
	require.NotNil(t, slot.PairedSender())
	require.NoError(t, scheduler.manager.AddDevice(slot))
	app := fiber.New()
	defer app.Shutdown()
	app.Use(middleware.Recovery(), middleware.DeviceMiddleware(scheduler.manager))
	rest.InitRestSend(app, NewScheduledSendService(nil, scheduler))
	for path, payload := range map[string]string{
		"/send/message": `"message":"hello"`,
		"/send/file":    `"file_url":"https://example.org/report.pdf"`,
	} {
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"phone":"12025550101","scheduled_at":"2026-09-21T11:00:00Z","timezone":"UTC",`+payload+`}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode, path)
	}
	total, err := repo.CountScheduledSends(domainChatStorage.ScheduledSendFilter{DeviceID: slot.ID()})
	require.NoError(t, err)
	require.Equal(t, 2, total)
}

func TestScheduledHTTPRetryAfterSQLiteDriverChange(t *testing.T) {
	// v10.2 generated this schedule ID for "device-a" and "legacy-key".
	const id = "b1fe544496ab05b2f484ccfeab7b1c5cac58335217e3ce6a787c12e4a421490b"
	const request = `{"phone":"12025550101","message":"hello","scheduled_at":"2026-09-21T18:00:00+07:00","timezone":"Asia/Jakarta","recurrence":"daily"}`
	dir := t.TempDir()
	path := filepath.Join(dir, "chat.db")
	db, err := sql.Open(sqlite.DriverName, path)
	require.NoError(t, err)
	require.NoError(t, chatstorage.NewStorageRepository(db).InitializeSchema())
	_, err = db.Exec(`INSERT INTO scheduled_sends
		(id, device_id, message_type, payload_json, phone, scheduled_at, next_run_at,
		 timezone, recurrence, status, lease_token, lease_until, pending_message_id)
		VALUES (?, 'device-a', 'text', ?, '12025550101@s.whatsapp.net', ?3, ?3,
		'Asia/Jakarta', 'daily', 'running', 'old', '2026-09-21 11:02:00 +0000 UTC', 'PINNED')`,
		id, request, "2026-09-21 11:00:00 +0000 UTC")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	base := &scheduleIDSendStub{}
	now := scheduleTestNow.Add(time.Hour + 3*time.Minute)
	scheduler, repo := newScheduleTestServiceAt(t, path, dir, base, now)
	app := fiber.New()
	defer app.Shutdown()
	app.Use(middleware.Recovery(), func(c fiber.Ctx) error {
		c.SetContext(scheduleTestContext())
		return c.Next()
	}, middleware.IdempotencyKey())
	rest.InitRestSend(app, NewScheduledSendService(base, scheduler))
	req := httptest.NewRequest("POST", "/send/message", strings.NewReader(request))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "legacy-key")
	res, err := app.Test(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, 200, res.StatusCode)
	var body struct{ Results domainSend.GenericResponse }
	require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
	require.Equal(t, id, body.Results.ScheduleID)
	require.Equal(t, "2026-09-21T11:00:00Z", body.Results.ScheduledAt)
	require.Empty(t, base.ids)

	scheduler.recoverInterrupted()
	require.NoError(t, scheduler.deliver(scheduleTestContext(), reclaimScheduleTestJob(t, repo, "retry")))
	require.Equal(t, []string{"PINNED"}, base.ids)
	next, err := repo.GetScheduledSend("device-a", id)
	require.NoError(t, err)
	require.NotNil(t, next)
	require.True(t, next.NextRunAt.Equal(scheduleTestNow.Add(25*time.Hour)))
}

// newScheduleTestServiceAt builds a scheduler with its own connection to the
// database at path, as a restarted process or a second worker has.
func newScheduleTestServiceAt(t *testing.T, path, mediaRoot string, base domainSend.ISendUsecase, now time.Time) (*ScheduleService, scheduleStore) {
	t.Helper()
	uri := sqlite.FormatChatStorageURI(path, config.ChatStorageEnableWAL, config.ChatStorageEnableForeignKeys)
	db, err := sql.Open(sqlite.DriverName, uri)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := chatstorage.NewStorageRepositoryWithMedia(db, BlastAssetCleanup(mediaRoot))
	require.NoError(t, repo.InitializeSchema())
	service := NewScheduleService(repo, base, nil, mediaRoot)
	service.now = func() time.Time { return now }
	return service, repo
}

// TestScheduledCrashMidSendResumesTheOccurrenceUnderItsMessageID: the process
// stops after the occurrence's id was pinned, with the send possibly on its
// way. The restarted scheduler must send that same occurrence under that same
// id and secret, keeping a recurring schedule on the interrupted slot.
func TestScheduledCrashMidSendResumesTheOccurrenceUnderItsMessageID(t *testing.T) {
	for _, recurrence := range []string{"once", "daily"} {
		t.Run(recurrence, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "chatstorage.db")
			mediaRoot := t.TempDir()
			slot := scheduleTestNow.Add(-time.Minute)

			crashed, crashedRepo := newScheduleTestServiceAt(t, path, mediaRoot, &scheduleIDSendStub{}, scheduleTestNow)
			claimed := claimScheduleTestJob(t, crashed, crashedRepo, newScheduleTestJob("job", recurrence, slot))
			pinnedCtx, err := crashed.pinOccurrenceMessageID(scheduleTestContext(), claimed)
			require.NoError(t, err)
			pinned := whatsapp.SendMessageIDFromContext(pinnedCtx)
			require.NotEmpty(t, pinned)
			// The process dies here: nothing records how the send ended.

			base := &scheduleIDSendStub{}
			afterLease := scheduleTestNow.Add(3 * time.Minute)
			restarted, repo := newScheduleTestServiceAt(t, path, mediaRoot, base, afterLease)
			restarted.recoverInterrupted()

			stored, err := repo.GetScheduledSend("device-a", "job")
			require.NoError(t, err)
			require.Equal(t, scheduleStatusActive, stored.Status, "an interrupted occurrence must be queued again")
			require.Equal(t, pinned, stored.PendingMessageID)
			require.True(t, slot.Equal(stored.NextRunAt), "the schedule must stay on the interrupted slot, got %s", stored.NextRunAt)
			require.Zero(t, stored.OccurrenceCount)
			require.Equal(t, 1, stored.Attempts)

			require.NoError(t, restarted.deliver(scheduleTestContext(), reclaimScheduleTestJob(t, repo, "lease-2")))
			require.Equal(t, []string{pinned}, base.ids, "the resumed send must use the pinned id")

			stored, err = repo.GetScheduledSend("device-a", "job")
			require.NoError(t, err)
			require.Equal(t, 1, stored.OccurrenceCount)
			require.Equal(t, pinned, stored.LastMessageID)
			require.Empty(t, stored.PendingMessageID, "the id is released once the send is recorded")
			if recurrence == "once" {
				require.Equal(t, scheduleStatusCompleted, stored.Status)
				return
			}
			require.Equal(t, scheduleStatusActive, stored.Status)
			require.True(t, slot.Add(24*time.Hour).Equal(stored.NextRunAt), "next run %s", stored.NextRunAt)

			// The following occurrence is a new message.
			require.NoError(t, restarted.deliver(scheduleTestContext(), reclaimScheduleTestJob(t, repo, "lease-3")))
			require.Len(t, base.ids, 2)
			require.NotEqual(t, pinned, base.ids[1])
		})
	}
}

// TestScheduledLeaseExpiryMidSendResendsUnderTheSameMessageID: a send outlives
// its lease and a second worker takes the occurrence over. Both send it, under
// the one pinned id; only the worker holding the lease records the result, and
// the first must not remove media the second still needs.
func TestScheduledLeaseExpiryMidSendResendsUnderTheSameMessageID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chatstorage.db")
	mediaRoot := t.TempDir()
	assets := filepath.Join(mediaRoot, "scheduled", "job")

	secondBase := &scheduleIDSendStub{}
	second, secondRepo := newScheduleTestServiceAt(t, path, mediaRoot, secondBase, scheduleTestNow.Add(3*time.Minute))

	var taken *domainChatStorage.ScheduledSend
	firstBase := &scheduleIDSendStub{}
	firstBase.fail = func(int) error {
		// The first worker's send is in flight when its lease lapses.
		second.processDue(context.Background())
		stored, err := secondRepo.GetScheduledSend("device-a", "job")
		require.NoError(t, err)
		require.Equal(t, scheduleStatusActive, stored.Status, "an occurrence whose lease lapsed must be queued again")
		require.Equal(t, firstBase.ids[0], stored.PendingMessageID)
		taken = reclaimScheduleTestJob(t, secondRepo, "lease-2")
		return nil
	}
	first, firstRepo := newScheduleTestServiceAt(t, path, mediaRoot, firstBase, scheduleTestNow)
	claimed := claimScheduleTestJob(t, first, firstRepo, newScheduleTestJob("job", "once", scheduleTestNow.Add(-time.Minute)))

	require.NoError(t, first.deliver(scheduleTestContext(), claimed))

	stored, err := firstRepo.GetScheduledSend("device-a", "job")
	require.NoError(t, err)
	require.Equal(t, scheduleStatusRunning, stored.Status, "a worker that lost its lease must not record the result")
	require.Equal(t, "lease-2", stored.LeaseToken)
	require.Zero(t, stored.OccurrenceCount)
	_, statErr := os.Stat(assets)
	require.NoError(t, statErr, "the worker that took over still needs the media")

	require.NotNil(t, taken)
	require.NoError(t, second.deliver(scheduleTestContext(), taken))
	require.Len(t, firstBase.ids, 1)
	require.Equal(t, firstBase.ids, secondBase.ids, "both workers must send under the same id")

	stored, err = secondRepo.GetScheduledSend("device-a", "job")
	require.NoError(t, err)
	require.Equal(t, scheduleStatusCompleted, stored.Status)
	require.Equal(t, 1, stored.OccurrenceCount)
	require.Equal(t, firstBase.ids[0], stored.LastMessageID)
	require.Empty(t, stored.PendingMessageID)
	_, statErr = os.Stat(assets)
	require.True(t, os.IsNotExist(statErr))
}

// TestScheduledInterruptedOccurrenceBeforeItsSendCostsNoAttempt: with no id
// pinned the send was never reached, so the occurrence is simply queued again.
func TestScheduledInterruptedOccurrenceBeforeItsSendCostsNoAttempt(t *testing.T) {
	service, repo := newScheduleTestService(t, &scheduleIDSendStub{})
	slot := scheduleTestNow.Add(-time.Hour)
	job := newScheduleTestJob("job", "daily", slot)
	job.Status = scheduleStatusRunning
	job.LeaseToken = "stale"
	job.Attempts = 2
	leaseUntil := scheduleTestNow.Add(-time.Minute)
	job.LeaseUntil = &leaseUntil
	require.NoError(t, repo.CreateScheduledSend(job))

	service.recoverInterrupted()

	stored, err := repo.GetScheduledSend("device-a", "job")
	require.NoError(t, err)
	require.Equal(t, scheduleStatusActive, stored.Status)
	require.Equal(t, 2, stored.Attempts)
	require.True(t, slot.Equal(stored.NextRunAt))
}

// TestScheduledInterruptedOccurrenceIsGivenUpWhenItsBudgetIsSpent: a send that
// keeps interrupting the worker is charged like one that keeps failing, and
// the occurrence after it starts with a fresh id.
func TestScheduledInterruptedOccurrenceIsGivenUpWhenItsBudgetIsSpent(t *testing.T) {
	service, repo := newScheduleTestService(t, &scheduleIDSendStub{})
	for _, recurrence := range []string{"once", "daily"} {
		job := newScheduleTestJob(recurrence, recurrence, scheduleTestNow.Add(-time.Hour))
		job.Status = scheduleStatusRunning
		job.LeaseToken = "stale"
		job.Attempts = scheduleMaxAttempts - 1
		job.PendingMessageID = "3EB0INTERRUPTED"
		leaseUntil := scheduleTestNow.Add(-time.Minute)
		job.LeaseUntil = &leaseUntil
		require.NoError(t, repo.CreateScheduledSend(job))
	}

	service.recoverInterrupted()

	once, err := repo.GetScheduledSend("device-a", "once")
	require.NoError(t, err)
	require.Equal(t, scheduleStatusFailed, once.Status)

	daily, err := repo.GetScheduledSend("device-a", "daily")
	require.NoError(t, err)
	require.Equal(t, scheduleStatusActive, daily.Status)
	require.True(t, scheduleTestNow.Add(23*time.Hour).Equal(daily.NextRunAt))
	require.Zero(t, daily.Attempts)
	require.Empty(t, daily.PendingMessageID)
}

// TestScheduleResumeAtALaterSlotDropsTheMessageID: a paused recurring job that
// resumes at its next slot gives up the missed occurrence, whose id may have
// reached WhatsApp; the next occurrence must not be sent as its duplicate. A
// one-time job resumes the same occurrence and keeps the id.
func TestScheduleResumeAtALaterSlotDropsTheMessageID(t *testing.T) {
	for recurrence, want := range map[string]string{"once": "3EB0PAUSED", "daily": ""} {
		t.Run(recurrence, func(t *testing.T) {
			service, repo := newScheduleTestService(t, &scheduleIDSendStub{})
			job := newScheduleTestJob("job", recurrence, scheduleTestNow.Add(-time.Hour))
			job.Status = scheduleStatusPaused
			job.Attempts = 1
			job.PendingMessageID = "3EB0PAUSED"
			job.PendingPollSecret = make([]byte, 32)
			require.NoError(t, repo.CreateScheduledSend(job))

			require.NoError(t, service.Resume(scheduleTestContext(), "job"))

			stored, err := repo.GetScheduledSend("device-a", "job")
			require.NoError(t, err)
			require.Equal(t, scheduleStatusActive, stored.Status)
			require.Equal(t, want, stored.PendingMessageID)
			if recurrence == "once" {
				require.Len(t, stored.PendingPollSecret, 32)
			} else {
				require.Empty(t, stored.PendingPollSecret)
			}
		})
	}
}
