package usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/metrics"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	fiberUtils "github.com/gofiber/utils/v2"
	"github.com/sirupsen/logrus"
)

const (
	scheduleStatusActive    = "active"
	scheduleStatusRunning   = "running"
	scheduleStatusPaused    = "paused"
	scheduleStatusCompleted = "completed"
	scheduleStatusFailed    = "failed"
	scheduleStatusCancelled = "cancelled"

	scheduleMaxAttempts = 10
)

// errScheduledPayload marks failures in the stored job itself (payload, type,
// media); retrying cannot fix them.
var errScheduledPayload = errors.New("invalid scheduled payload")

type scheduleStore interface {
	domainChatStorage.ScheduledSendRepository
	messageLookup
}

type ScheduleService struct {
	repo       scheduleStore
	operations map[string]scheduleOperation
	base       domainSend.ISendUsecase
	manager    *whatsapp.DeviceManager
	mediaRoot  string
	now        func() time.Time
	// newMessageID returns a fresh WhatsApp message id for an occurrence.
	newMessageID func(ctx context.Context) string
	once         sync.Once
	done         chan struct{}
}

func NewScheduleService(repo scheduleStore, base domainSend.ISendUsecase, manager *whatsapp.DeviceManager, mediaRoot string) *ScheduleService {
	s := &ScheduleService{
		repo:         repo,
		base:         base,
		manager:      manager,
		mediaRoot:    mediaRoot,
		now:          func() time.Time { return time.Now().UTC() },
		newMessageID: newScheduledMessageID,
		done:         make(chan struct{}),
	}
	s.operations = s.scheduleOperations()
	return s
}

func (s *ScheduleService) Create(ctx context.Context, messageType, phone, summary string, options domainSend.ScheduleOptions, request any, upload *multipart.FileHeader) (domainSend.GenericResponse, error) {
	deviceID := scheduleDeviceID(ctx)
	if deviceID == "" {
		return domainSend.GenericResponse{}, fmt.Errorf("device identification required")
	}
	jobID := fiberUtils.UUIDv4()
	assetDir := jobID
	key := whatsapp.IdempotencyKeyFromContext(ctx)
	if key != "" {
		// The schedule itself remembers the key across restarts, even for an
		// offline slot. Each occurrence still gets its own WhatsApp message ID.
		sum := sha256.Sum256([]byte("gowa-schedule\x00" + deviceID + "\x00" + key))
		jobID = hex.EncodeToString(sum[:])
		release, err := sendIdempotency.acquire(ctx, jobID)
		if err != nil {
			return domainSend.GenericResponse{}, err
		}
		defer release()
		// A retry can arrive after scheduled_at or after the source was deleted.
		prior, err := s.repo.GetScheduledSend(deviceID, jobID)
		if err != nil {
			return domainSend.GenericResponse{}, err
		}
		if prior != nil {
			if !s.currentSlot(ctx, deviceID) {
				return domainSend.GenericResponse{}, pkgError.ErrDeviceNotFound
			}
			return replayScheduledSend(prior, phone)
		}
		// Keep uploads private to this attempt if another process wins the insert.
		assetDir = filepath.Join(jobID, assetDir)
	}
	spec, err := validations.ParseScheduleOptions(options, s.now())
	if err != nil {
		return domainSend.GenericResponse{}, err
	}
	if !spec.ScheduledAt.IsZero() {
		spec.ScheduledAt = spec.ScheduledAt.UTC()
	}
	operation, ok := s.operations[messageType]
	if !ok {
		return domainSend.GenericResponse{}, fmt.Errorf("%w: unsupported scheduled message type %q", errScheduledPayload, messageType)
	}
	if err := operation.validate(ctx, request); err != nil {
		return domainSend.GenericResponse{}, err
	}
	dir := filepath.Join(s.mediaRoot, "scheduled", assetDir)
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			_ = os.RemoveAll(dir)
		}
	}()
	assetMeta, err := persistAsset(dir, messageType, upload)
	if err != nil {
		return domainSend.GenericResponse{}, err
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return domainSend.GenericResponse{}, fmt.Errorf("serialize scheduled send: %w", err)
	}
	assetsJSON, err := json.Marshal(assetMeta)
	if err != nil {
		return domainSend.GenericResponse{}, fmt.Errorf("serialize scheduled media: %w", err)
	}
	weekdaysJSON, _ := json.Marshal(spec.Weekdays)
	job := &domainChatStorage.ScheduledSend{
		ID:              jobID,
		DeviceID:        deviceID,
		MessageType:     messageType,
		PayloadJSON:     string(payload),
		AssetsJSON:      string(assetsJSON),
		Phone:           phone,
		Summary:         summary,
		ScheduledAt:     spec.ScheduledAt,
		NextRunAt:       spec.ScheduledAt,
		Timezone:        spec.Timezone,
		Recurrence:      spec.Recurrence,
		WeekdaysJSON:    string(weekdaysJSON),
		DayOfMonth:      spec.DayOfMonth,
		EndAt:           spec.EndAt,
		OccurrenceLimit: spec.OccurrenceLimit,
		Status:          scheduleStatusActive,
	}
	// An upload can outlive its device. Serialize just the insert with purge,
	// after the attachment has been copied and before the slot can be reused.
	slot, _ := whatsapp.DeviceFromContext(ctx)
	unlock, err := slot.LockLogin(ctx)
	if err != nil {
		return domainSend.GenericResponse{}, err
	}
	defer unlock()
	if !s.currentSlot(ctx, deviceID) {
		return domainSend.GenericResponse{}, pkgError.ErrDeviceNotFound
	}
	if err := s.repo.CreateScheduledSend(job); err != nil {
		if key != "" || upload != nil {
			// The insert may have committed before the connection failed.
			// Keep this upload if the stored job owns it or cannot be checked.
			prior, readErr := s.repo.GetScheduledSend(deviceID, jobID)
			switch {
			case readErr != nil:
				cleanupOnError = false
			case prior != nil && upload != nil && prior.AssetsJSON == job.AssetsJSON:
				cleanupOnError = false
				return scheduleReceipt(prior), nil
			case prior != nil && key != "":
				return replayScheduledSend(prior, phone)
			}
		}
		return domainSend.GenericResponse{}, fmt.Errorf("create scheduled send: %w", err)
	}
	cleanupOnError = false
	return scheduleReceipt(job), nil
}

func replayScheduledSend(job *domainChatStorage.ScheduledSend, phone string) (domainSend.GenericResponse, error) {
	if job.Phone != phone {
		return domainSend.GenericResponse{}, pkgError.IdempotencyKeyReusedError(
			"Idempotency-Key was already used for a send to a different recipient")
	}
	metrics.Inc(metrics.IdempotentReplays)
	return scheduleReceipt(job), nil
}

func scheduleReceipt(job *domainChatStorage.ScheduledSend) domainSend.GenericResponse {
	// Replay the original response, even when a recurring job has advanced.
	first := job.ScheduledAt.UTC().Format(time.RFC3339)
	return domainSend.GenericResponse{
		Status:      "Message scheduled",
		ScheduleID:  job.ID,
		ScheduledAt: first,
		NextRunAt:   first,
	}
}

func (s *ScheduleService) List(ctx context.Context, filter domainSend.ScheduleFilter) (domainSend.ScheduleListResponse, error) {
	if err := validations.ValidateListSchedules(ctx, &filter); err != nil {
		return domainSend.ScheduleListResponse{}, err
	}
	scope := domainChatStorage.ScheduledSendFilter{
		DeviceID:    scheduleDeviceID(ctx),
		Status:      filter.Status,
		Search:      filter.Search,
		MessageType: filter.MessageType,
		Limit:       filter.Limit,
		Offset:      filter.Offset,
	}
	response := domainSend.ScheduleListResponse{
		Pagination: pagination.Metadata{Limit: filter.Limit, Offset: filter.Offset},
	}
	total, err := s.repo.CountScheduledSends(scope)
	if err != nil {
		return response, err
	}
	response.Pagination.Total = total
	jobs, err := s.repo.ListScheduledSends(scope)
	if err != nil {
		return response, err
	}
	if !s.currentSlot(ctx, scope.DeviceID) {
		return domainSend.ScheduleListResponse{}, pkgError.ErrDeviceNotFound
	}
	result := make([]domainSend.Schedule, 0, len(jobs))
	for _, job := range jobs {
		view, err := scheduleView(job)
		if err != nil {
			return response, err
		}
		result = append(result, view)
	}
	response.Data = result
	return response, nil
}

func (s *ScheduleService) Get(ctx context.Context, id string) (*domainSend.Schedule, error) {
	job, err := s.scheduledSend(ctx, id)
	if err != nil {
		return nil, err
	}
	view, err := scheduleView(job)
	if err != nil {
		return nil, err
	}
	return &view, nil
}

func (s *ScheduleService) Pause(ctx context.Context, id string) error {
	job, release, err := s.beginScheduleChange(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	return s.changeStatus(job, "paused", []string{scheduleStatusActive}, scheduleStatusPaused, nil)
}

func (s *ScheduleService) Resume(ctx context.Context, id string) error {
	job, release, err := s.beginScheduleChange(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	next := job.NextRunAt
	if !next.After(s.now()) {
		next = s.now()
		// A recurring job resumes at its next slot instead of sending the
		// missed one; with no slot left it is finished.
		if job.Recurrence != "once" {
			slot, ok := s.nextRun(job, job.OccurrenceCount)
			if !ok {
				if err := s.changeStatus(job, "resumed", []string{scheduleStatusPaused}, scheduleStatusCompleted, nil); err != nil {
					return err
				}
				s.cleanupAssets(job)
				return nil
			}
			next = slot
			// The missed occurrence may have reached WhatsApp under its
			// pinned id; the next one must not be sent as its duplicate.
			if err := s.repo.ClearScheduledSendPendingMessageID(job.DeviceID, job.ID); err != nil {
				return err
			}
		}
	}
	return s.changeStatus(job, "resumed", []string{scheduleStatusPaused}, scheduleStatusActive, &next)
}

func (s *ScheduleService) Cancel(ctx context.Context, id string) error {
	job, release, err := s.beginScheduleChange(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	if err := s.changeStatus(job, "cancelled", []string{scheduleStatusActive, scheduleStatusPaused, scheduleStatusFailed}, scheduleStatusCancelled, nil); err != nil {
		return err
	}
	s.cleanupAssets(job)
	return nil
}

func (s *ScheduleService) currentSlot(ctx context.Context, id string) bool {
	if s.manager == nil {
		return true
	}
	_, ok := s.manager.GetDeviceForRequest(ctx, id)
	return ok
}

// Serialize schedule controls before reading next_run_at, separately from
// login and inbox provisioning. The reservation also protects against purge.
func (s *ScheduleService) beginScheduleChange(ctx context.Context, id string) (*domainChatStorage.ScheduledSend, func(), error) {
	slot, _ := whatsapp.DeviceFromContext(ctx)
	if slot == nil {
		return nil, nil, pkgError.ErrDeviceNotFound
	}
	unlock, err := sendIdempotency.acquire(ctx, "schedule-control:"+slot.ID())
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		unlock()
		return nil, nil, err
	}
	unreserve, ok := slot.BeginScheduleChange()
	if !ok {
		// Logout and purge drain sends under the login gate. The worker cannot
		// claim this job meanwhile, so wait. A purge fails the ownership check.
		gate, err := slot.LockLogin(ctx)
		if err != nil {
			unlock()
			return nil, nil, err
		}
		unreserve, ok = slot.BeginScheduleChange()
		gate()
	}
	if !ok {
		unlock()
		return nil, nil, pkgError.ErrDeviceNotFound
	}
	release := func() {
		unreserve()
		unlock()
	}
	job, err := s.scheduledSend(ctx, id)
	if err != nil {
		release()
		return nil, nil, err
	}
	return job, release, nil
}

func (s *ScheduleService) scheduledSend(ctx context.Context, id string) (*domainChatStorage.ScheduledSend, error) {
	deviceID := scheduleDeviceID(ctx)
	if strings.TrimSpace(deviceID) == "" {
		return nil, fmt.Errorf("device identification required")
	}
	job, err := s.repo.GetScheduledSend(deviceID, id)
	if err != nil {
		return nil, err
	}
	if !s.currentSlot(ctx, deviceID) {
		return nil, pkgError.ErrDeviceNotFound
	}
	if job == nil {
		return nil, pkgError.ErrScheduledSendNotFound
	}
	return job, nil
}

// changeStatus applies the transition only while the job is still in one of
// the from statuses, so it cannot race the worker (a running job is never a
// source) into a duplicate send.
func (s *ScheduleService) changeStatus(job *domainChatStorage.ScheduledSend, action string, from []string, status string, nextRunAt *time.Time) error {
	changed, err := s.repo.SetScheduledSendStatus(job.DeviceID, job.ID, from, status, nextRunAt)
	if err != nil {
		return err
	}
	if !changed {
		return pkgError.ValidationError(fmt.Sprintf("scheduled send cannot be %s while %s", action, job.Status))
	}
	return nil
}

func scheduleDeviceID(ctx context.Context) string {
	if instance, ok := whatsapp.DeviceFromContext(ctx); ok && instance != nil {
		return instance.ID()
	}
	return ""
}

func scheduleView(job *domainChatStorage.ScheduledSend) (domainSend.Schedule, error) {
	var weekdays []int
	if strings.TrimSpace(job.WeekdaysJSON) != "" {
		if err := json.Unmarshal([]byte(job.WeekdaysJSON), &weekdays); err != nil {
			return domainSend.Schedule{}, err
		}
	}
	nextRunAt := timePtr(job.NextRunAt)
	if job.Status == scheduleStatusCompleted || job.Status == scheduleStatusFailed || job.Status == scheduleStatusCancelled {
		nextRunAt = nil
	}
	return domainSend.Schedule{
		ID: job.ID, MessageType: job.MessageType, Phone: job.Phone, Summary: job.Summary, Status: job.Status,
		ScheduledAt: job.ScheduledAt, NextRunAt: nextRunAt, Timezone: job.Timezone,
		Recurrence: job.Recurrence, Weekdays: weekdays, DayOfMonth: job.DayOfMonth, EndAt: job.EndAt,
		OccurrenceLimit: job.OccurrenceLimit, OccurrenceCount: job.OccurrenceCount, Attempts: job.Attempts,
		LastRunAt: job.LastRunAt, LastMessageID: job.LastMessageID, LastError: job.LastError,
		CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt,
	}, nil
}

func timePtr(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return &value
}

func (s *ScheduleService) Start(ctx context.Context) {
	s.once.Do(func() {
		s.garbageCollectAssets()
		go func() {
			defer close(s.done)
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				s.processDue(ctx)
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	})
}

// Done is closed once the worker started by Start has exited.
func (s *ScheduleService) Done() <-chan struct{} {
	return s.done
}

// garbageCollectAssets removes media directories no live job owns. If the live
// set cannot be read it deletes nothing.
func (s *ScheduleService) garbageCollectAssets() {
	garbageCollectSendAssets(filepath.Join(s.mediaRoot, "scheduled"), s.repo.ListScheduledSendIDs, func(root, id string) {
		_ = os.RemoveAll(filepath.Join(root, id))
	})
}

func garbageCollectSendAssets(root string, liveIDs func() ([]string, error), removeOrphan func(root, id string)) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	ids, err := liveIDs()
	if err != nil {
		logrus.WithError(err).Warn("send media cleanup skipped")
		return
	}
	known := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		known[id] = struct{}{}
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, ok := known[entry.Name()]; !ok {
			removeOrphan(root, entry.Name())
		}
	}
}

func (s *ScheduleService) processDue(ctx context.Context) {
	s.recoverInterrupted()
	for ctx.Err() == nil {
		now := s.now()
		job, err := s.repo.ClaimNextScheduledSend(now, now.Add(2*time.Minute), fiberUtils.UUIDv4())
		if err != nil {
			logrus.WithError(err).Error("scheduled send worker failed to claim jobs")
			return
		}
		if job == nil {
			return
		}
		if err := s.processJob(ctx, job); err != nil {
			logrus.WithError(err).WithField("schedule_id", job.ID).Warn("scheduled send failed")
		}
	}
}

// recoverInterrupted returns occurrences whose lease lapsed to the queue: the
// process stopped mid-send, or the send outlived its lease.
//
// New-protocol attempts reuse their persisted identity and poll secret. This
// avoids creating a fresh message identity after an ambiguous outcome; it does
// not guarantee exactly-once delivery. Only the current lease holder records
// the result. Legacy unknown attempts retain conservative skip/fail recovery.
//
// The slot (next_run_at) and the occurrence count are left alone, so a
// recurring schedule resumes the interrupted occurrence, not the one after it.
// A pinned occurrence is charged an attempt: a send that keeps taking the
// process down runs out of budget like one that keeps failing.
func (s *ScheduleService) recoverInterrupted() {
	const reason = "execution interrupted before completion"
	for {
		now := s.now()
		job, err := s.repo.ClaimExpiredScheduledSend(now, now.Add(2*time.Minute), fiberUtils.UUIDv4())
		if err != nil {
			logrus.WithError(err).Warn("scheduled send worker failed to recover interrupted jobs")
			return
		}
		if job == nil {
			return
		}
		attempts := job.Attempts
		if job.PendingMessageID != "" {
			attempts++
		}
		if job.LegacyAttemptUnknown || attempts >= scheduleMaxAttempts {
			err = s.skipOccurrence(job, reason)
		} else {
			err = s.repo.RetryScheduledSend(job.ID, job.LeaseToken, reason, attempts, job.NextRunAt)
		}
		if err != nil {
			logrus.WithError(err).WithField("schedule_id", job.ID).Warn("scheduled send worker failed to recover interrupted job")
		}
	}
}

func (s *ScheduleService) processJob(parent context.Context, job *domainChatStorage.ScheduledSend) error {
	// An occurrence delayed by an offline device, downtime, or retries must not
	// go out once the series has ended.
	if job.EndAt != nil && s.now().After(*job.EndAt) {
		changed, err := s.repo.SetScheduledSendStatus(job.DeviceID, job.ID, []string{scheduleStatusRunning}, scheduleStatusCompleted, nil)
		if err != nil || !changed {
			return err
		}
		s.cleanupAssets(job)
		return nil
	}
	var instance *whatsapp.DeviceInstance
	if s.manager != nil {
		instance, _ = s.manager.GetDevice(job.DeviceID)
	}
	if instance == nil || instance.GetClient() == nil || !instance.IsConnected() || !instance.IsLoggedIn() {
		// Waiting for the device is not the job's fault, so it costs no attempt.
		return s.repo.DeferScheduledSend(job.ID, job.LeaseToken, "device is offline", s.now().Add(30*time.Second))
	}
	// Detached from the worker context so shutdown does not abort a send
	// already in flight.
	ctx, cancel := context.WithTimeout(whatsapp.ContextWithDevice(context.WithoutCancel(parent), instance), 2*time.Minute)
	defer cancel()
	return s.deliver(ctx, job)
}

// pinOccurrenceMessageID returns ctx carrying the WhatsApp message id of the
// occurrence being attempted, choosing and storing one on the first attempt.
//
// The identity and poll secret are stored together before dispatch. Every retry
// reuses them, including after a crash, without claiming exactly-once delivery.
func (s *ScheduleService) pinOccurrenceMessageID(ctx context.Context, job *domainChatStorage.ScheduledSend) (context.Context, error) {
	// Use the same paired client for ID generation and dispatch. Remote
	// logout can clear Store.ID while the slot is still being reset.
	slot, _ := whatsapp.DeviceFromContext(ctx)
	sender := slot.PairedSender()
	if sender == nil {
		return ctx, pkgError.ErrNotLoggedIn
	}
	ctx = whatsapp.ContextWithDevice(ctx, sender)
	messageID, pollSecret := job.PendingMessageID, job.PendingPollSecret
	if messageID == "" {
		messageID = s.newMessageID(ctx)
		if job.MessageType == "poll" {
			pollSecret = make([]byte, 32)
			if _, err := rand.Read(pollSecret); err != nil {
				return ctx, fmt.Errorf("generate poll secret: %w", err)
			}
		}
	}
	held, err := s.repo.SetScheduledSendPendingAttempt(job.ID, job.LeaseToken, messageID, pollSecret, s.now())
	if err != nil {
		return ctx, fmt.Errorf("store the message id of the occurrence: %w", err)
	}
	if !held {
		return ctx, errScheduleLeaseLost
	}
	job.PendingMessageID, job.PendingPollSecret = messageID, pollSecret
	ctx = whatsapp.ContextWithSendMessageID(ctx, job.PendingMessageID)
	return whatsapp.ContextWithPollSecret(ctx, job.PendingPollSecret), nil
}

// errScheduleLeaseLost: the job was taken from this worker (cancelled,
// paused, or its lease expired) before the occurrence could be sent.
var errScheduleLeaseLost = errors.New("scheduled send is no longer claimed by this worker")

// newScheduledMessageID returns a fresh WhatsApp message id for an occurrence.
func newScheduledMessageID(ctx context.Context) string {
	sender, _ := whatsapp.DeviceFromContext(ctx)
	return sender.GenerateMessageID()
}

func (s *ScheduleService) deliver(ctx context.Context, job *domainChatStorage.ScheduledSend) error {
	// Legacy active retries and resumed paused attempts also have an unknown
	// outcome; they must not acquire a new identity and repeat that occurrence.
	if job.LegacyAttemptUnknown {
		return s.skipOccurrence(job, "legacy attempt outcome is unknown")
	}
	ctx, err := s.pinOccurrenceMessageID(ctx, job)
	if errors.Is(err, errScheduleLeaseLost) {
		// Nothing was sent and the job is no longer ours to reschedule.
		return err
	}
	if err != nil {
		return s.waitForDispatch(job, err, 30*time.Second)
	}
	// The gate decides after the upload. Do not prepare a send it would refuse now.
	sender, _ := whatsapp.DeviceFromContext(ctx)
	var response domainSend.GenericResponse
	if err = whatsapp.Pacing.Limited(ctx, sender); err == nil {
		response, err = s.dispatch(ctx, job)
	} else if _, limited := errors.AsType[pkgError.SendPacingError](err); !limited {
		return s.waitForDispatch(job, err, 30*time.Second)
	}
	if err != nil {
		if paced, limited := errors.AsType[pkgError.SendPacingError](err); limited {
			return s.waitForDispatch(job, err, paced.RetryAfter)
		}
		if _, failed := errors.AsType[pacingReadError](err); failed {
			return s.waitForDispatch(job, err, 30*time.Second)
		}
		var validationErr pkgError.ValidationError
		if errors.As(err, &validationErr) || errors.Is(err, errScheduledPayload) {
			if failErr := s.repo.FailScheduledSend(job.ID, job.LeaseToken, err.Error()); failErr != nil {
				return failErr
			}
			if !s.stillPending(job) {
				s.cleanupAssets(job)
			}
			return err
		}
		// Another attempt would upload the media again for the same answer.
		_, refused := errors.AsType[pkgError.GroupAdminRequiredError](err)
		if refused || job.Attempts+1 >= scheduleMaxAttempts {
			if skipErr := s.skipOccurrence(job, err.Error()); skipErr != nil {
				return skipErr
			}
			return err
		}
		if retryErr := s.retry(job, err.Error()); retryErr != nil {
			return retryErr
		}
		return err
	}
	count := job.OccurrenceCount + 1
	next, recurring := s.nextRun(job, count)
	status := scheduleStatusCompleted
	if recurring {
		status = scheduleStatusActive
	}
	if err := s.repo.CompleteScheduledSend(job.ID, job.LeaseToken, status, response.MessageID, count, timePtr(next)); err != nil {
		return err
	}
	if status == scheduleStatusCompleted && !s.stillPending(job) {
		s.cleanupAssets(job)
	}
	return nil
}

// stillPending reports whether the job is still to be sent by another worker:
// this one's lease lapsed, so its terminal transition may not have been recorded.
// Terminal jobs cannot be resumed; active, running, and paused jobs need media.
func (s *ScheduleService) stillPending(job *domainChatStorage.ScheduledSend) bool {
	stored, err := s.repo.GetScheduledSend(job.DeviceID, job.ID)
	if err != nil {
		// Unknown: keep the media, the startup cleanup removes it later.
		return true
	}
	return stored != nil && (stored.Status == scheduleStatusActive || stored.Status == scheduleStatusRunning || stored.Status == scheduleStatusPaused)
}

// Nothing was dispatched. Keep this occurrence and its remaining attempts.
func (s *ScheduleService) waitForDispatch(job *domainChatStorage.ScheduledSend, err error, delay time.Duration) error {
	if retryErr := s.repo.DeferScheduledSend(job.ID, job.LeaseToken, err.Error(), s.now().Add(delay)); retryErr != nil {
		return retryErr
	}
	return err
}

func (s *ScheduleService) retry(job *domainChatStorage.ScheduledSend, reason string) error {
	shift := job.Attempts
	if shift > 8 {
		shift = 8
	}
	delay := 15 * time.Second * time.Duration(1<<shift)
	if delay > 5*time.Minute {
		delay = 5 * time.Minute
	}
	return s.repo.RetryScheduledSend(job.ID, job.LeaseToken, reason, job.Attempts+1, s.now().Add(delay))
}

// skipOccurrence gives up on the current occurrence: a recurring job moves on
// to its next slot with a fresh attempt budget, anything else fails.
func (s *ScheduleService) skipOccurrence(job *domainChatStorage.ScheduledSend, reason string) error {
	if next, ok := s.nextRun(job, job.OccurrenceCount); ok {
		return s.repo.RetryScheduledSend(job.ID, job.LeaseToken, reason, 0, next)
	}
	if err := s.repo.FailScheduledSend(job.ID, job.LeaseToken, reason); err != nil {
		return err
	}
	if !s.stillPending(job) {
		s.cleanupAssets(job)
	}
	return nil
}

func (s *ScheduleService) nextRun(job *domainChatStorage.ScheduledSend, count int) (time.Time, bool) {
	if job.Recurrence == "once" || (job.OccurrenceLimit > 0 && count >= job.OccurrenceLimit) {
		return time.Time{}, false
	}
	location, err := time.LoadLocation(job.Timezone)
	if err != nil {
		return time.Time{}, false
	}
	var weekdays []int
	_ = json.Unmarshal([]byte(job.WeekdaysJSON), &weekdays)
	spec := validations.ScheduleSpec{ScheduledAt: job.ScheduledAt, Timezone: job.Timezone, Location: location, Recurrence: job.Recurrence, Weekdays: weekdays, DayOfMonth: job.DayOfMonth, EndAt: job.EndAt, OccurrenceLimit: job.OccurrenceLimit}
	next, ok := validations.NextScheduleOccurrence(spec, s.now())
	return next, ok
}

func (s *ScheduleService) cleanupAssets(job *domainChatStorage.ScheduledSend) {
	_ = os.RemoveAll(filepath.Join(s.mediaRoot, "scheduled", job.ID))
}

// scheduledSendService preserves ISendUsecase while intercepting only message
// operations that carry a non-empty ScheduleOptions value.
type scheduledSendService struct {
	base      domainSend.ISendUsecase
	scheduler *ScheduleService
}

// SendInteractiveReply bypasses scheduling: a reply to a bot's menu only makes sense right away.
func (s *scheduledSendService) SendInteractiveReply(ctx context.Context, req domainSend.InteractiveReplyRequest) (domainSend.GenericResponse, error) {
	return s.base.SendInteractiveReply(ctx, req)
}

// SendInteractive bypasses scheduling because interactive requests are immediate-only.
func (s *scheduledSendService) SendInteractive(ctx context.Context, req domainSend.InteractiveRequest) (domainSend.GenericResponse, error) {
	return s.base.SendInteractive(ctx, req)
}

func NewScheduledSendService(base domainSend.ISendUsecase, scheduler *ScheduleService) domainSend.ISendUsecase {
	return &scheduledSendService{base: base, scheduler: scheduler}
}

func (s *scheduledSendService) SendText(ctx context.Context, req domainSend.MessageRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendText(ctx, req)
	}
	return s.scheduler.Create(ctx, "text", req.Phone, req.Message, req.ScheduleOptions, req, nil)
}
func (s *scheduledSendService) SendImage(ctx context.Context, req domainSend.ImageRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendImage(ctx, req)
	}
	return s.scheduler.Create(ctx, "image", req.Phone, req.Caption, req.ScheduleOptions, req, req.Image)
}
func (s *scheduledSendService) SendFile(ctx context.Context, req domainSend.FileRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendFile(ctx, req)
	}
	return s.scheduler.Create(ctx, "file", req.Phone, req.Caption, req.ScheduleOptions, req, req.File)
}
func (s *scheduledSendService) SendVideo(ctx context.Context, req domainSend.VideoRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendVideo(ctx, req)
	}
	return s.scheduler.Create(ctx, "video", req.Phone, req.Caption, req.ScheduleOptions, req, req.Video)
}
func (s *scheduledSendService) SendAudio(ctx context.Context, req domainSend.AudioRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendAudio(ctx, req)
	}
	return s.scheduler.Create(ctx, "audio", req.Phone, "Audio", req.ScheduleOptions, req, req.Audio)
}
func (s *scheduledSendService) SendSticker(ctx context.Context, req domainSend.StickerRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendSticker(ctx, req)
	}
	return s.scheduler.Create(ctx, "sticker", req.Phone, "Sticker", req.ScheduleOptions, req, req.Sticker)
}
func (s *scheduledSendService) SendContact(ctx context.Context, req domainSend.ContactRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendContact(ctx, req)
	}
	return s.scheduler.Create(ctx, "contact", req.Phone, req.ContactName, req.ScheduleOptions, req, nil)
}
func (s *scheduledSendService) SendLink(ctx context.Context, req domainSend.LinkRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendLink(ctx, req)
	}
	return s.scheduler.Create(ctx, "link", req.Phone, req.Caption, req.ScheduleOptions, req, nil)
}
func (s *scheduledSendService) SendLocation(ctx context.Context, req domainSend.LocationRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendLocation(ctx, req)
	}
	return s.scheduler.Create(ctx, "location", req.Phone, "Location", req.ScheduleOptions, req, nil)
}
func (s *scheduledSendService) SendPoll(ctx context.Context, req domainSend.PollRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendPoll(ctx, req)
	}
	return s.scheduler.Create(ctx, "poll", req.Phone, req.Question, req.ScheduleOptions, req, nil)
}
func (s *scheduledSendService) SendPresence(ctx context.Context, req domainSend.PresenceRequest) (domainSend.GenericResponse, error) {
	return s.base.SendPresence(ctx, req)
}
func (s *scheduledSendService) SendChatPresence(ctx context.Context, req domainSend.ChatPresenceRequest) (domainSend.GenericResponse, error) {
	if req.IsScheduled() {
		return domainSend.GenericResponse{}, pkgError.ValidationError("chat presence cannot be scheduled")
	}
	return s.base.SendChatPresence(ctx, req)
}
func (s *scheduledSendService) SendForward(ctx context.Context, req domainSend.ForwardRequest) (domainSend.GenericResponse, error) {
	if !req.IsScheduled() {
		return s.base.SendForward(ctx, req)
	}
	return s.scheduler.Create(ctx, "forward", req.Phone, "Forwarded message", req.ScheduleOptions, req, nil)
}

var _ domainSend.IScheduleUsecase = (*ScheduleService)(nil)
var _ domainSend.ISendUsecase = (*scheduledSendService)(nil)
