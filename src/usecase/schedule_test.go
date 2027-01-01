package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

type scheduleSendStub struct {
	domainSend.ISendUsecase
	sendText func() (domainSend.GenericResponse, error)
	sendFile func(domainSend.FileRequest)
}

func (s *scheduleSendStub) SendText(context.Context, domainSend.MessageRequest) (domainSend.GenericResponse, error) {
	return s.sendText()
}

func (s *scheduleSendStub) SendFile(_ context.Context, req domainSend.FileRequest) (domainSend.GenericResponse, error) {
	s.sendFile(req)
	return domainSend.GenericResponse{}, nil
}

func TestPersistAssetRejectsExistingFile(t *testing.T) {
	dir := t.TempDir()
	file, cleanup, err := utils.NewMultipartFile("file", "report.bin", "text/plain", bytes.NewBufferString("replacement"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	path := filepath.Join(dir, "attachment")
	require.NoError(t, os.WriteFile(path, []byte("original"), 0600))
	_, err = persistAsset(dir, "file", file)
	require.ErrorAs(t, err, new(pkgError.InternalServerError))
	require.NotContains(t, err.Error(), dir)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "original", string(content))
}

func TestScheduledDocumentPreservesExplicitMIME(t *testing.T) {
	data := bytes.Repeat([]byte("private fixture\n"), 100_000)
	var dispatched *domainSend.FileRequest
	base := &scheduleSendStub{sendFile: func(req domainSend.FileRequest) {
		dispatched = &req
		require.NotNil(t, req.File)
		content, err := utils.ReadMultipartFile(req.File)
		require.NoError(t, err)
		require.Equal(t, sha256.Sum256(data), sha256.Sum256(content))
	}}
	scheduler, repo := newScheduleTestService(t, base)
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("slot-a", nil, nil))
	file, cleanup, err := utils.NewMultipartFile("file", "report.bin", "text/plain", bytes.NewReader(data))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	response, err := NewScheduledSendService(base, scheduler).SendFile(ctx, domainSend.FileRequest{
		BaseRequest: domainSend.BaseRequest{
			Phone: "628123456789",
			ScheduleOptions: domainSend.ScheduleOptions{
				ScheduledAt: scheduleTestNow.Add(time.Hour).Format(time.RFC3339),
				Timezone:    "UTC",
			},
		},
		File: file, MIMEType: "text/plain",
	})
	require.NoError(t, err)
	created, err := repo.GetScheduledSend("slot-a", response.ScheduleID)
	require.NoError(t, err)
	require.NotNil(t, created)
	cleanup()
	_, err = utils.ReadMultipartFile(file)
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = scheduler.dispatch(ctx, created)
	require.NoError(t, err)
	require.NotNil(t, dispatched)
	require.Equal(t, "text/plain", dispatched.MIMEType)
	require.Equal(t, "report.bin", dispatched.File.Filename)
	_, err = utils.ReadMultipartFile(dispatched.File)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestScheduledMediaReadFailureKeepsPathPrivate(t *testing.T) {
	scheduler, repo := newScheduleTestService(t, nil)
	ctx := scheduleTestContext()
	file, cleanup, err := utils.NewMultipartFile("file", "report.txt", "text/plain", bytes.NewBufferString("private"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	req := domainSend.FileRequest{BaseRequest: domainSend.BaseRequest{Phone: "12025550101"}, File: file}
	options := domainSend.ScheduleOptions{ScheduledAt: scheduleTestNow.Add(time.Hour).Format(time.RFC3339), Timezone: "UTC"}
	receipt, err := scheduler.Create(ctx, "file", req.Phone, "report", options, req, file)
	require.NoError(t, err)
	job := reclaimScheduleTestJob(t, repo, "lease")
	scheduler.cleanupAssets(job)

	failure := scheduler.deliver(ctx, job)
	require.ErrorIs(t, failure, errScheduledPayload)
	require.ErrorContains(t, failure, "attachment")
	require.NotContains(t, failure.Error(), scheduler.mediaRoot)
	stored, err := scheduler.Get(ctx, receipt.ScheduleID)
	require.NoError(t, err)
	require.Equal(t, scheduleStatusFailed, stored.Status)
	require.Equal(t, failure.Error(), stored.LastError)
	page, err := scheduler.List(ctx, domainSend.ScheduleFilter{})
	require.NoError(t, err)
	require.Len(t, page.Data, 1)
	require.Equal(t, failure.Error(), page.Data[0].LastError)
}

func TestScheduledSendStoresUserFacingDeviceID(t *testing.T) {
	base := &scheduleSendStub{}
	service, repo := newScheduleTestService(t, base)
	decorated := NewScheduledSendService(base, service)
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance("slot-a", nil, nil))
	response, err := decorated.SendText(ctx, domainSend.MessageRequest{
		BaseRequest: domainSend.BaseRequest{
			Phone: "628123456789",
			ScheduleOptions: domainSend.ScheduleOptions{
				ScheduledAt: "2026-09-21T11:00:00Z",
				Timezone:    "UTC",
			},
		},
		Message: "hello",
	})
	require.NoError(t, err)
	require.NotEmpty(t, response.ScheduleID)
	created, err := repo.GetScheduledSend("slot-a", response.ScheduleID)
	require.NoError(t, err)
	require.NotNil(t, created)
	require.Equal(t, "slot-a", created.DeviceID)
	require.Equal(t, "text", created.MessageType)
}

func TestScheduleRejectsReusedSlot(t *testing.T) {
	service, repo := newScheduleTestService(t, nil)
	service.manager = whatsapp.NewDeviceManager(nil, nil, repo.(domainChatStorage.IChatStorageRepository))
	old := whatsapp.NewDeviceInstance("sales", nil, nil)
	require.NoError(t, service.manager.AddDevice(old))
	ctx := whatsapp.ContextWithDevice(t.Context(), old)
	file, cleanup, err := utils.NewMultipartFile("file", "report.txt", "text/plain", bytes.NewBufferString("private"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	req := domainSend.FileRequest{BaseRequest: domainSend.BaseRequest{Phone: "12025550101"}, File: file}
	options := domainSend.ScheduleOptions{ScheduledAt: scheduleTestNow.Add(time.Hour).Format(time.RFC3339), Timezone: "UTC"}

	// Replace the slot after initial admission, while the upload is prepared.
	next := whatsapp.NewDeviceInstance(old.ID(), nil, nil)
	op := service.operations["file"]
	validate := op.validate
	op.validate = func(ctx context.Context, v any) error {
		require.NoError(t, service.manager.PurgeDevice(t.Context(), old.ID()))
		require.NoError(t, service.manager.AddDevice(next))
		return validate(ctx, v)
	}
	service.operations["file"] = op
	_, err = service.Create(ctx, "file", req.Phone, "report", options, req, file)
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	ids, err := repo.ListScheduledSendIDs()
	require.NoError(t, err)
	require.Empty(t, ids)
	assets, err := os.ReadDir(filepath.Join(service.mediaRoot, "scheduled"))
	require.NoError(t, err)
	require.Empty(t, assets)

	// The old request cannot replay, read or cancel the new owner's job.
	ctx = whatsapp.ContextWithIdempotencyKey(ctx, "shared-key")
	send := NewScheduledSendService(nil, service)
	msg := domainSend.MessageRequest{BaseRequest: domainSend.BaseRequest{Phone: req.Phone, ScheduleOptions: options}, Message: "hello"}
	replacement := whatsapp.ContextWithDevice(ctx, next)
	receipt, err := send.SendText(replacement, msg)
	require.NoError(t, err)
	_, err = send.SendText(ctx, msg)
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	_, err = service.List(ctx, domainSend.ScheduleFilter{})
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	_, err = service.Get(ctx, receipt.ScheduleID)
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	require.ErrorIs(t, service.Cancel(ctx, receipt.ScheduleID), pkgError.ErrDeviceNotFound)

	// Purge cannot replace the slot between the ownership check and update.
	_, release, err := service.beginScheduleChange(replacement, receipt.ScheduleID)
	require.NoError(t, err)
	purge, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err = service.manager.PurgeDevice(purge, next.ID())
	release()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, service.Cancel(replacement, receipt.ScheduleID))
	require.NoError(t, service.manager.PurgeDevice(t.Context(), next.ID()))
}

func TestScheduleControlDoesNotWaitForLogin(t *testing.T) {
	service, repo := newScheduleTestService(t, nil)
	service.manager = whatsapp.NewDeviceManager(nil, nil, nil)
	slot := whatsapp.NewDeviceInstance("device-a", nil, nil)
	require.NoError(t, service.manager.AddDevice(slot))
	job := newScheduleTestJob("job", "once", scheduleTestNow)
	require.NoError(t, repo.CreateScheduledSend(job))

	// Chatwoot inbox provisioning can hold this gate while a job comes due.
	unlock, err := slot.LockLogin(t.Context())
	require.NoError(t, err)
	defer unlock()
	ctx, cancel := context.WithTimeout(whatsapp.ContextWithDevice(t.Context(), slot), time.Second)
	defer cancel()
	require.NoError(t, service.Pause(ctx, job.ID))
	require.NoError(t, service.Resume(ctx, job.ID))
	require.NoError(t, service.Cancel(ctx, job.ID))
	claimed, err := repo.ClaimNextScheduledSend(scheduleTestNow, scheduleTestNow.Add(time.Minute), "lease")
	require.NoError(t, err)
	require.Nil(t, claimed)
}

type blockedLogoutRegistry struct {
	domainChatStorage.IChatStorageRepository
	entered, resume chan struct{}
}

func (r blockedLogoutRegistry) UpdateDeviceSession(record *domainChatStorage.DeviceRecord) (bool, error) {
	close(r.entered)
	<-r.resume
	return r.IChatStorageRepository.UpdateDeviceSession(record)
}

func TestScheduleControlWaitsForLogout(t *testing.T) {
	service, repo := newScheduleTestService(t, nil)
	registry := blockedLogoutRegistry{repo.(domainChatStorage.IChatStorageRepository), make(chan struct{}), make(chan struct{})}
	service.manager = whatsapp.NewDeviceManager(nil, nil, registry)
	slot := whatsapp.NewDeviceInstance("device-a", nil, nil)
	require.NoError(t, service.manager.AddDevice(slot))
	job := newScheduleTestJob("job", "once", scheduleTestNow)
	require.NoError(t, repo.CreateScheduledSend(job))

	loggedOut := make(chan error, 1)
	go func() { loggedOut <- service.manager.LogoutDeviceKeepSlot(context.Background(), slot.ID()) }()
	<-registry.entered
	// Logout keeps the slot and its schedules, so this is not a missing device.
	ctx := whatsapp.ContextWithDevice(t.Context(), slot)
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, service.Cancel(wait, job.ID), context.DeadlineExceeded)
	cancelled := make(chan error, 1)
	go func() { cancelled <- service.Cancel(ctx, job.ID) }()
	close(registry.resume)
	require.NoError(t, <-loggedOut)
	require.NoError(t, <-cancelled)
	stored, err := repo.GetScheduledSend(job.DeviceID, job.ID)
	require.NoError(t, err)
	require.Equal(t, scheduleStatusCancelled, stored.Status)
}

func TestScheduleControlsSerializePerSlot(t *testing.T) {
	service, repo := newScheduleTestService(t, nil)
	ctx := scheduleTestContext()
	job := newScheduleTestJob("daily", "daily", scheduleTestNow.Add(time.Hour))
	job.Status = scheduleStatusPaused
	require.NoError(t, repo.CreateScheduledSend(job))
	other := newScheduleTestJob("other", "once", scheduleTestNow)
	other.DeviceID = "device-b"
	require.NoError(t, repo.CreateScheduledSend(other))

	// A second Resume must not read the same paused occurrence. That stale
	// next_run_at could overwrite a later occurrence after another Pause.
	_, release, err := service.beginScheduleChange(ctx, job.ID)
	require.NoError(t, err)
	defer release()
	otherCtx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance(other.DeviceID, nil, nil))
	require.NoError(t, service.Cancel(otherCtx, other.ID))
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, service.Resume(wait, job.ID), context.DeadlineExceeded)
	stored, err := repo.GetScheduledSend(job.DeviceID, job.ID)
	require.NoError(t, err)
	require.Equal(t, scheduleStatusPaused, stored.Status)
}

func TestScheduledSendIdempotency(t *testing.T) {
	service, repo := newScheduleTestService(t, &scheduleSendStub{sendFile: func(req domainSend.FileRequest) {
		got, err := utils.ReadMultipartFile(req.File)
		require.NoError(t, err)
		require.Equal(t, "original", string(got))
	}})
	sender := NewScheduledSendService(nil, service)
	ctx := whatsapp.ContextWithIdempotencyKey(scheduleTestContext(), "private-key")
	file, cleanup, err := utils.NewMultipartFile("file", "report.txt", "text/plain", bytes.NewBufferString("original"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	req := domainSend.FileRequest{
		BaseRequest: domainSend.BaseRequest{
			Phone: "628123456789",
			ScheduleOptions: domainSend.ScheduleOptions{
				ScheduledAt: scheduleTestNow.Add(time.Hour).Format(time.RFC3339), Timezone: "UTC", Recurrence: "daily",
			},
		},
		File: file,
	}
	var wg sync.WaitGroup
	var responses [4]domainSend.GenericResponse
	var errs [4]error
	for i := range responses {
		wg.Go(func() { responses[i], errs[i] = sender.SendFile(ctx, req) })
	}
	wg.Wait()
	first := responses[0]
	for i := range responses {
		require.NoError(t, errs[i])
		require.Equal(t, first, responses[i])
	}
	require.NotEmpty(t, first.ScheduleID)
	require.NotContains(t, first.ScheduleID, "private-key")
	jobs, err := repo.ListScheduledSends(domainChatStorage.ScheduledSendFilter{DeviceID: "device-a"})
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	_, err = service.dispatch(ctx, jobs[0])
	require.NoError(t, err)

	otherCtx := whatsapp.ContextWithDevice(ctx, whatsapp.NewDeviceInstance("device-b", nil, nil))
	other, err := sender.SendFile(otherCtx, req)
	require.NoError(t, err)
	require.NotEqual(t, first.ScheduleID, other.ScheduleID)

	// A delayed retry after restart must return the original receipt even
	// when the series has advanced beyond the first scheduled time.
	next := scheduleTestNow.Add(25 * time.Hour)
	changed, err := repo.SetScheduledSendStatus("device-a", first.ScheduleID, []string{"active"}, "active", &next)
	require.NoError(t, err)
	require.True(t, changed)
	restarted := NewScheduleService(repo, nil, nil, service.mediaRoot)
	restarted.now = func() time.Time { return scheduleTestNow.Add(2 * time.Hour) }
	sender = NewScheduledSendService(nil, restarted)
	replay, err := sender.SendFile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	req.Phone = "628123456780"
	_, err = sender.SendFile(ctx, req)
	var reused pkgError.IdempotencyKeyReusedError
	require.ErrorAs(t, err, &reused)
}

func TestHydrateAssetPreservesContentType(t *testing.T) {
	cases := []struct {
		name  string
		asset scheduledAsset
		want  string
	}{
		{
			name:  "uses stored content type",
			asset: scheduledAsset{Filename: "photo.png", ContentType: "image/png"},
			want:  "image/png",
		},
		{
			name:  "falls back to the filename extension",
			asset: scheduledAsset{Filename: "photo.jpg"},
			want:  "image/jpeg",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.asset.Filename)
			require.NoError(t, os.WriteFile(path, []byte("media-bytes"), 0o600))
			asset := tc.asset
			asset.Path = path

			hydrated, err := hydrateAsset(asset, "image")
			require.NoError(t, err)
			require.NotNil(t, hydrated)
			defer hydrated.cleanup()

			require.Equal(t, tc.want, hydrated.Header.Header.Get("Content-Type"))
			require.Equal(t, tc.asset.Filename, hydrated.Header.Filename)
		})
	}
}

func TestHydrateAssetStreamsLargeMediaIntact(t *testing.T) {
	// Larger than ReadForm's memory limit, so the part goes through a temp file.
	data := bytes.Repeat([]byte("0123456789abcdef"), 1<<17)
	path := filepath.Join(t.TempDir(), "clip.mp4")
	require.NoError(t, os.WriteFile(path, data, 0o600))

	hydrated, err := hydrateAsset(scheduledAsset{Path: path, Filename: "clip.mp4", ContentType: "video/mp4"}, "video")
	require.NoError(t, err)
	defer hydrated.cleanup()

	file, err := hydrated.Header.Open()
	require.NoError(t, err)
	defer file.Close()
	got, err := io.ReadAll(file)
	require.NoError(t, err)
	require.Equal(t, data, got)
}

var scheduleTestNow = time.Date(2026, 9, 21, 10, 0, 0, 0, time.UTC)

func newScheduleTestService(t *testing.T, base domainSend.ISendUsecase) (*ScheduleService, scheduleStore) {
	t.Helper()
	return newScheduleTestServiceAt(t, filepath.Join(t.TempDir(), "chatstorage.db"), t.TempDir(), base, scheduleTestNow)
}

func newScheduleTestJob(id, recurrence string, nextRunAt time.Time) *domainChatStorage.ScheduledSend {
	return &domainChatStorage.ScheduledSend{
		ID: id, DeviceID: "device-a", MessageType: "text", PayloadJSON: `{"phone":"628123456789","message":"hello"}`,
		AssetsJSON: "{}", Phone: "628123456789", ScheduledAt: nextRunAt, NextRunAt: nextRunAt,
		Timezone: "UTC", Recurrence: recurrence, WeekdaysJSON: "[]", Status: scheduleStatusActive,
	}
}

// claimScheduleTestJob stores job and leases it the way the worker does.
func claimScheduleTestJob(t *testing.T, service *ScheduleService, repo scheduleStore, job *domainChatStorage.ScheduledSend) *domainChatStorage.ScheduledSend {
	t.Helper()
	require.NoError(t, repo.CreateScheduledSend(job))
	require.NoError(t, os.MkdirAll(filepath.Join(service.mediaRoot, "scheduled", job.ID), 0o700))
	claimed, err := repo.ClaimNextScheduledSend(scheduleTestNow, scheduleTestNow.Add(2*time.Minute), "lease-"+job.ID)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	return claimed
}

func scheduleTestContext() context.Context {
	client := whatsapp.ClientFromContext(scopeContext(scopeDeviceA))
	return whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance("device-a", client, nil))
}

func TestScheduleDeliverClassifiesFailures(t *testing.T) {
	tests := []struct {
		name         string
		recurrence   string
		attempts     int
		send         func() (domainSend.GenericResponse, error)
		wantStatus   string
		wantAttempts int
		wantNext     time.Time
		wantAssets   bool
	}{
		{
			name:       "transient error retries and counts the attempt",
			recurrence: "once",
			send: func() (domainSend.GenericResponse, error) {
				return domainSend.GenericResponse{}, errors.New("info query timed out")
			},
			wantStatus:   scheduleStatusActive,
			wantAttempts: 1,
			wantNext:     scheduleTestNow.Add(15 * time.Second),
			wantAssets:   true,
		},
		{
			name:       "invalid jid is transient",
			recurrence: "once",
			attempts:   2,
			send: func() (domainSend.GenericResponse, error) {
				return domainSend.GenericResponse{}, pkgError.InvalidJID("user is not registered")
			},
			wantStatus:   scheduleStatusActive,
			wantAttempts: 3,
			wantNext:     scheduleTestNow.Add(time.Minute),
			wantAssets:   true,
		},
		{
			name:         "panic is recovered into a retry",
			recurrence:   "once",
			send:         func() (domainSend.GenericResponse, error) { panic(pkgError.ErrNotConnected) },
			wantStatus:   scheduleStatusActive,
			wantAttempts: 1,
			wantNext:     scheduleTestNow.Add(15 * time.Second),
			wantAssets:   true,
		},
		{
			name:       "send pacing waits for the allowance without using an attempt",
			recurrence: "once",
			attempts:   scheduleMaxAttempts - 1,
			send: func() (domainSend.GenericResponse, error) {
				return domainSend.GenericResponse{}, pkgError.SendPacingError{Reason: "the daily allowance of 20 sends is used up", RetryAfter: 2 * time.Hour}
			},
			wantStatus:   scheduleStatusActive,
			wantAttempts: scheduleMaxAttempts - 1,
			wantNext:     scheduleTestNow.Add(2 * time.Hour),
			wantAssets:   true,
		},
		{
			name:       "validation error fails permanently",
			recurrence: "once",
			send: func() (domainSend.GenericResponse, error) {
				return domainSend.GenericResponse{}, pkgError.ValidationError("phone is invalid")
			},
			wantStatus: scheduleStatusFailed,
		},
		{
			name:       "exhausted one-time job fails",
			recurrence: "once",
			attempts:   scheduleMaxAttempts - 1,
			send: func() (domainSend.GenericResponse, error) {
				return domainSend.GenericResponse{}, errors.New("upload failed")
			},
			wantStatus:   scheduleStatusFailed,
			wantAttempts: scheduleMaxAttempts - 1,
		},
		{
			name:       "refused group status skips a recurring occurrence at once",
			recurrence: "daily",
			send: func() (domainSend.GenericResponse, error) {
				return domainSend.GenericResponse{}, normalizeSendError(whatsmeow.ErrNoPermissionInGroup)
			},
			wantStatus: scheduleStatusActive,
			wantNext:   scheduleTestNow.Add(24*time.Hour - time.Minute),
			wantAssets: true,
		},
		{
			name:       "refused one-time group status fails at once",
			recurrence: "once",
			send: func() (domainSend.GenericResponse, error) {
				return domainSend.GenericResponse{}, normalizeSendError(whatsmeow.ErrNoPermissionInGroup)
			},
			wantStatus: scheduleStatusFailed,
		},
		{
			name:       "exhausted recurring job skips to its next slot",
			recurrence: "daily",
			attempts:   scheduleMaxAttempts - 1,
			send: func() (domainSend.GenericResponse, error) {
				return domainSend.GenericResponse{}, errors.New("upload failed")
			},
			wantStatus: scheduleStatusActive,
			wantNext:   scheduleTestNow.Add(24*time.Hour - time.Minute),
			wantAssets: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, repo := newScheduleTestService(t, &scheduleSendStub{sendText: tt.send})
			job := newScheduleTestJob("job", tt.recurrence, scheduleTestNow.Add(-time.Minute))
			job.Attempts = tt.attempts
			claimed := claimScheduleTestJob(t, service, repo, job)

			require.Error(t, service.deliver(scheduleTestContext(), claimed))

			stored, err := repo.GetScheduledSend("device-a", "job")
			require.NoError(t, err)
			require.Equal(t, tt.wantStatus, stored.Status)
			require.Equal(t, tt.wantAttempts, stored.Attempts)
			require.NotEmpty(t, stored.LastError)
			if !tt.wantNext.IsZero() {
				require.True(t, tt.wantNext.Equal(stored.NextRunAt), "next run %s, want %s", stored.NextRunAt, tt.wantNext)
			}
			_, statErr := os.Stat(filepath.Join(service.mediaRoot, "scheduled", "job"))
			require.Equal(t, tt.wantAssets, statErr == nil)
		})
	}
}

func TestScheduledSendPacingReadFailurePreservesLastAttempt(t *testing.T) {
	f := newPacingFixture(t, []int{5}, nil)
	f.service.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return utils.ParseJID(phone) }
	f.service.chatStorageRepo = failingPacingCount{f.repo}
	service, repo := newScheduleTestService(t, f.service)
	job := newScheduleTestJob("paced", "once", scheduleTestNow)
	job.Attempts = scheduleMaxAttempts - 1
	claimed := claimScheduleTestJob(t, service, repo, job)

	require.ErrorContains(t, service.deliver(f.ctx, claimed), "database is locked")
	require.Zero(t, f.sends.Load())
	stored, err := repo.GetScheduledSend(job.DeviceID, job.ID)
	require.NoError(t, err)
	require.Equal(t, scheduleStatusActive, stored.Status)
	require.Equal(t, job.Attempts, stored.Attempts)
	require.NotEmpty(t, stored.PendingMessageID)
	require.Equal(t, claimed.PendingMessageID, stored.PendingMessageID)
	require.True(t, stored.NextRunAt.Equal(scheduleTestNow.Add(30*time.Second)))

	f.service.chatStorageRepo = f.repo
	service.now = func() time.Time { return stored.NextRunAt }
	retry, err := repo.ClaimNextScheduledSend(service.now(), service.now().Add(2*time.Minute), "retry")
	require.NoError(t, err)
	require.NotNil(t, retry)
	require.NoError(t, service.deliver(f.ctx, retry))
	require.EqualValues(t, 1, f.sends.Load())
}

func TestScheduledSendWaitsBeforePreparingMedia(t *testing.T) {
	f := newPacingFixture(t, []int{300}, nil)
	old, shared := config.SendPacingPerMinute, whatsapp.Pacing
	t.Cleanup(func() { config.SendPacingPerMinute, whatsapp.Pacing = old, shared })
	config.SendPacingPerMinute = 1
	require.NoError(t, f.send(pacingContact(1)))
	f.restart()
	whatsapp.Pacing = f.service.pacing

	service, repo := newScheduleTestService(t, &scheduleSendStub{sendText: func() (domainSend.GenericResponse, error) {
		t.Error("prepared a message while the account was limited")
		return domainSend.GenericResponse{}, nil
	}})
	job := newScheduleTestJob("paced", "once", scheduleTestNow)
	claimed := claimScheduleTestJob(t, service, repo, job)
	requirePaced(t, service.deliver(f.ctx, claimed), time.Minute, "minute")
	stored, err := repo.GetScheduledSend(job.DeviceID, job.ID)
	require.NoError(t, err)
	require.Equal(t, scheduleStatusActive, stored.Status)
	require.Zero(t, stored.Attempts)
	require.Equal(t, claimed.PendingMessageID, stored.PendingMessageID)
	require.True(t, stored.NextRunAt.Equal(scheduleTestNow.Add(time.Minute)))
}

func TestScheduledPollPacingPreservesPendingAttempt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		attempts int
	}{
		{"before first send", 0},
		{"before last send", scheduleMaxAttempts - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPacingFixture(t, []int{1}, nil)
			f.service.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return utils.ParseJID(phone) }
			service, repo := newScheduleTestService(t, f.service)
			job := newScheduleTestJob("paced-poll", "once", scheduleTestNow)
			job.Attempts = tc.attempts
			job.MessageType = "poll"
			job.PayloadJSON = `{"phone":"628123456789","question":"Lunch?","options":["Pizza","Sushi"],"max_answer":1}`
			first := claimScheduleTestJob(t, service, repo, job)
			f.service.chatStorageRepo = failingPacingCount{f.repo}
			require.ErrorContains(t, service.deliver(f.ctx, first), "database is locked")
			require.NotEmpty(t, first.PendingMessageID)
			require.Len(t, first.PendingPollSecret, 32)
			reclaim := func(token string) *domainChatStorage.ScheduledSend {
				t.Helper()
				next := reclaimScheduleTestJob(t, repo, token)
				require.Equal(t, job.Attempts, next.Attempts)
				require.Equal(t, first.PendingMessageID, next.PendingMessageID)
				require.Equal(t, first.PendingPollSecret, next.PendingPollSecret)
				return next
			}
			f.service.chatStorageRepo = f.repo
			f.stored("phone", pacingContact(1), true, f.now)
			requirePaced(t, service.deliver(f.ctx, reclaim("limited")), 12*time.Hour, "daily allowance")
			require.NoError(t, service.Pause(f.ctx, job.ID))
			require.NoError(t, service.Resume(f.ctx, job.ID))
			require.NoError(t, service.processJob(f.ctx, reclaim("offline")))
			reclaim("retry")
			require.Zero(t, f.sends.Load())
		})
	}
}

func TestScheduleDeliverFailsForwardOfDeletedMessage(t *testing.T) {
	service, repo := newScheduleTestService(t, &scheduleSendStub{})
	job := newScheduleTestJob("job", "daily", scheduleTestNow.Add(-time.Minute))
	job.MessageType = "forward"
	job.PayloadJSON = `{"phone":"628123456789","message_id":"gone"}`
	claimed := claimScheduleTestJob(t, service, repo, job)

	require.Error(t, service.deliver(scheduleTestContext(), claimed))

	stored, err := repo.GetScheduledSend("device-a", "job")
	require.NoError(t, err)
	require.Equal(t, scheduleStatusFailed, stored.Status)
	require.Contains(t, stored.LastError, "not found")
}

func TestScheduleProcessJobOfflineDeviceKeepsAttempts(t *testing.T) {
	manager := whatsapp.NewDeviceManager(nil, nil, nil)
	manager.AddDevice(whatsapp.NewDeviceInstance("device-a", nil, nil))
	for name, dm := range map[string]*whatsapp.DeviceManager{"missing manager": nil, "device without client": manager} {
		t.Run(name, func(t *testing.T) {
			service, repo := newScheduleTestService(t, &scheduleSendStub{sendText: func() (domainSend.GenericResponse, error) {
				t.Fatal("offline device must not send")
				return domainSend.GenericResponse{}, nil
			}})
			service.manager = dm
			job := newScheduleTestJob("job", "once", scheduleTestNow.Add(-time.Minute))
			job.Attempts = 4
			claimed := claimScheduleTestJob(t, service, repo, job)

			require.NoError(t, service.processJob(context.Background(), claimed))

			stored, err := repo.GetScheduledSend("device-a", "job")
			require.NoError(t, err)
			require.Equal(t, scheduleStatusActive, stored.Status)
			require.Equal(t, 4, stored.Attempts)
			require.True(t, scheduleTestNow.Add(30*time.Second).Equal(stored.NextRunAt))
		})
	}
}

func TestScheduleProcessJobEndsOverdueSeriesPastEndAt(t *testing.T) {
	service, repo := newScheduleTestService(t, &scheduleSendStub{sendText: func() (domainSend.GenericResponse, error) {
		t.Fatal("no send may happen after end_at")
		return domainSend.GenericResponse{}, nil
	}})
	// The occurrence was due before end_at but is only picked up after it.
	job := newScheduleTestJob("job", "daily", scheduleTestNow.Add(-2*time.Hour))
	endAt := scheduleTestNow.Add(-time.Hour)
	job.EndAt = &endAt
	claimed := claimScheduleTestJob(t, service, repo, job)

	require.NoError(t, service.processJob(context.Background(), claimed))

	stored, err := repo.GetScheduledSend("device-a", "job")
	require.NoError(t, err)
	require.Equal(t, scheduleStatusCompleted, stored.Status)
	_, statErr := os.Stat(filepath.Join(service.mediaRoot, "scheduled", "job"))
	require.True(t, os.IsNotExist(statErr))
}

func TestScheduleProcessDueRequeuesInterruptedJobs(t *testing.T) {
	service, repo := newScheduleTestService(t, &scheduleSendStub{sendText: func() (domainSend.GenericResponse, error) {
		t.Fatal("the device is offline: nothing may be sent")
		return domainSend.GenericResponse{}, nil
	}})
	for _, job := range []*domainChatStorage.ScheduledSend{
		newScheduleTestJob("once", "once", scheduleTestNow.Add(-time.Hour)),
		newScheduleTestJob("daily", "daily", scheduleTestNow.Add(-time.Hour)),
	} {
		job.Status = scheduleStatusRunning
		job.LeaseToken = "stale"
		leaseUntil := scheduleTestNow.Add(-time.Minute)
		job.LeaseUntil = &leaseUntil
		require.NoError(t, repo.CreateScheduledSend(job))
		require.NoError(t, os.MkdirAll(filepath.Join(service.mediaRoot, "scheduled", job.ID), 0o700))
	}

	service.processDue(context.Background())

	// Both are back in the queue for the same occurrence (here waiting for
	// the device), not failed and not moved to the next slot.
	for _, id := range []string{"once", "daily"} {
		stored, err := repo.GetScheduledSend("device-a", id)
		require.NoError(t, err)
		require.Equal(t, scheduleStatusActive, stored.Status, id)
		require.Zero(t, stored.OccurrenceCount, id)
		require.True(t, scheduleTestNow.Add(30*time.Second).Equal(stored.NextRunAt), "%s next run %s", id, stored.NextRunAt)
		_, statErr := os.Stat(filepath.Join(service.mediaRoot, "scheduled", id))
		require.NoError(t, statErr, id)
	}
}

func TestScheduleResumeOverdueJobs(t *testing.T) {
	endAt := scheduleTestNow.Add(-time.Minute)
	tests := []struct {
		name       string
		recurrence string
		endAt      *time.Time
		wantStatus string
		wantNext   time.Time
		wantAssets bool
	}{
		{name: "one-time job sends now", recurrence: "once", wantStatus: scheduleStatusActive, wantNext: scheduleTestNow, wantAssets: true},
		{name: "recurring job jumps to its next slot", recurrence: "daily", wantStatus: scheduleStatusActive, wantNext: scheduleTestNow.Add(23 * time.Hour), wantAssets: true},
		{name: "recurring job past end_at completes", recurrence: "daily", endAt: &endAt, wantStatus: scheduleStatusCompleted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, repo := newScheduleTestService(t, &scheduleSendStub{})
			job := newScheduleTestJob("job", tt.recurrence, scheduleTestNow.Add(-time.Hour))
			job.Status = scheduleStatusPaused
			job.EndAt = tt.endAt
			require.NoError(t, repo.CreateScheduledSend(job))
			require.NoError(t, os.MkdirAll(filepath.Join(service.mediaRoot, "scheduled", "job"), 0o700))

			require.NoError(t, service.Resume(scheduleTestContext(), "job"))

			stored, err := repo.GetScheduledSend("device-a", "job")
			require.NoError(t, err)
			require.Equal(t, tt.wantStatus, stored.Status)
			if !tt.wantNext.IsZero() {
				require.True(t, tt.wantNext.Equal(stored.NextRunAt), "next run %s, want %s", stored.NextRunAt, tt.wantNext)
			}
			_, statErr := os.Stat(filepath.Join(service.mediaRoot, "scheduled", "job"))
			require.Equal(t, tt.wantAssets, statErr == nil)
		})
	}
}

func TestScheduleStatusChangesReportNotFoundAndConflicts(t *testing.T) {
	service, repo := newScheduleTestService(t, &scheduleSendStub{})
	ctx := scheduleTestContext()
	running := newScheduleTestJob("running", "once", scheduleTestNow)
	running.Status = scheduleStatusRunning
	require.NoError(t, repo.CreateScheduledSend(running))

	_, err := service.Get(ctx, "missing")
	require.ErrorIs(t, err, pkgError.ErrScheduledSendNotFound)
	require.ErrorIs(t, service.Cancel(ctx, "missing"), pkgError.ErrScheduledSendNotFound)

	var validationErr pkgError.ValidationError
	require.ErrorAs(t, service.Pause(ctx, "running"), &validationErr)
	require.ErrorContains(t, service.Pause(ctx, "running"), "cannot be paused while running")
	require.ErrorAs(t, service.Cancel(ctx, "running"), &validationErr)
	require.ErrorAs(t, service.Resume(ctx, "running"), &validationErr)
}

type scheduleIDsRepoStub struct {
	scheduleStore
	ids []string
	err error
}

func (r *scheduleIDsRepoStub) ListScheduledSendIDs() ([]string, error) {
	return r.ids, r.err
}

func TestScheduleGarbageCollectAssets(t *testing.T) {
	tests := []struct {
		name     string
		repo     *scheduleIDsRepoStub
		wantLive bool
		wantDead bool
	}{
		{name: "removes directories without a live job", repo: &scheduleIDsRepoStub{ids: []string{"live"}}, wantLive: true},
		{name: "deletes nothing when the live set is unknown", repo: &scheduleIDsRepoStub{err: errors.New("database is locked")}, wantLive: true, wantDead: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, repo := newScheduleTestService(t, nil)
			tt.repo.scheduleStore = repo
			service.repo = tt.repo
			for _, id := range []string{"live", "dead"} {
				require.NoError(t, os.MkdirAll(filepath.Join(service.mediaRoot, "scheduled", id), 0o700))
			}

			service.garbageCollectAssets()

			_, liveErr := os.Stat(filepath.Join(service.mediaRoot, "scheduled", "live"))
			_, deadErr := os.Stat(filepath.Join(service.mediaRoot, "scheduled", "dead"))
			require.Equal(t, tt.wantLive, liveErr == nil)
			require.Equal(t, tt.wantDead, deadErr == nil)
		})
	}
}

func TestScheduledSendRejectsUnschedulableRequests(t *testing.T) {
	service, _ := newScheduleTestService(t, &scheduleSendStub{})
	decorated := NewScheduledSendService(&scheduleSendStub{}, service)
	options := domainSend.ScheduleOptions{ScheduledAt: scheduleTestNow.Add(time.Hour).Format(time.RFC3339), Timezone: "UTC"}
	var validationErr pkgError.ValidationError

	_, err := decorated.SendChatPresence(scheduleTestContext(), domainSend.ChatPresenceRequest{
		BaseRequest: domainSend.BaseRequest{ScheduleOptions: options}, Phone: "628123456789", Action: "start",
	})
	require.ErrorAs(t, err, &validationErr)

	_, err = decorated.SendForward(scheduleTestContext(), domainSend.ForwardRequest{
		ScheduleOptions: options, Phone: "628123456789", MessageID: "3EB0MISSING",
	})
	require.ErrorAs(t, err, &validationErr)
	require.ErrorContains(t, err, "not found")
}

func TestScheduleOperationBindings(t *testing.T) {
	service := NewScheduleService(nil, nil, nil, t.TempDir())
	payloads := map[string]any{
		"text": domainSend.MessageRequest{}, "image": domainSend.ImageRequest{},
		"file": domainSend.FileRequest{}, "video": domainSend.VideoRequest{},
		"audio": domainSend.AudioRequest{}, "sticker": domainSend.StickerRequest{},
		"contact": domainSend.ContactRequest{}, "link": domainSend.LinkRequest{},
		"location": domainSend.LocationRequest{}, "poll": domainSend.PollRequest{},
		"forward": domainSend.ForwardRequest{},
	}
	require.Len(t, service.operations, len(payloads))
	for kind, empty := range payloads {
		t.Run(kind, func(t *testing.T) {
			require.NoError(t, validations.ValidateListSchedules(t.Context(), &domainSend.ScheduleFilter{MessageType: kind}))
			require.Contains(t, service.operations, kind)
			// A correctly typed but empty request must reach the validator.
			var invalid pkgError.ValidationError
			require.ErrorAs(t, service.operations[kind].validate(t.Context(), empty), &invalid)
			_, err := service.dispatch(t.Context(), &domainChatStorage.ScheduledSend{MessageType: kind, PayloadJSON: "{"})
			require.ErrorIs(t, err, errScheduledPayload)
		})
	}
	require.ErrorIs(t, service.operations["file"].validate(t.Context(), domainSend.ImageRequest{}), errScheduledPayload)
	_, err := service.dispatch(t.Context(), &domainChatStorage.ScheduledSend{MessageType: "unknown", PayloadJSON: "{}"})
	require.ErrorIs(t, err, errScheduledPayload)
}
