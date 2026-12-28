package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestBlastPublicErrors(t *testing.T) {
	const secret = "/private/storage/file?token=secret"
	for _, tc := range []struct {
		name, reason string
		err          error
	}{
		{"unknown cause", "send", errors.New(strings.Repeat(secret, 100))},
		{"registration", "registered", pkgError.InvalidJID("Phone " + secret + " is not on whatsapp")},
		{"recipient", "registered", fmt.Errorf("%s: %w", secret, whatsmeow.ErrRecipientNotOnWhatsApp)},
		{"server", "rejected", fmt.Errorf("%s: %w 401", secret, whatsmeow.ErrServerReturnedError)},
		{"ack", "uncertain", fmt.Errorf("%s: %w", secret, whatsmeow.ErrMessageTimedOut)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx, req := blastFixture(t, blastFake{send: func(context.Context, send.MessageRequest) error { return tc.err }}, 1)
			checkBlastError(t, s, ctx, req, tc.reason)
		})
	}
	for _, reason := range []string{"upload", "missing"} {
		t.Run(reason, func(t *testing.T) {
			base := NewSendService(nil)
			var uploaded bool
			base.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) {
				return types.NewJID("12025550123", types.DefaultUserServer), nil
			}
			base.uploadMediaFn = func(context.Context, *whatsmeow.Client, whatsmeow.MediaType, []byte, types.JID) (whatsmeow.UploadResponse, error) {
				uploaded = true
				return whatsmeow.UploadResponse{}, errors.New(secret)
			}
			s, ctx, req := blastFixture(t, base, 1)
			file, cleanup, err := utils.NewMultipartFile("file", "demo.txt", "text/plain", strings.NewReader("demo"))
			require.NoError(t, err)
			t.Cleanup(cleanup)
			req.MessageType, req.Media = "file", file
			checkBlastError(t, s, ctx, req, reason)
			require.Equal(t, reason == "upload", uploaded)
		})
	}
}

func checkBlastError(t *testing.T, s *BlastService, ctx context.Context, req send.BlastRequest, reason string) {
	t.Helper()
	s.online = func(*whatsmeow.Client) bool { return true }
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	if reason == "missing" {
		stored, err := s.lookup(ctx, job.ID)
		require.NoError(t, err)
		removeBlastAsset(s.root, job.ID, stored.AssetJSON)
	}
	s.runDue(ctx)
	s.writes.Wait()
	result, err := s.Get(ctx, job.ID)
	require.NoError(t, err)
	rows, err := s.Recipients(ctx, job.ID, send.BlastFilter{})
	require.NoError(t, err)
	require.Len(t, rows.Data, 1)
	require.Equal(t, result.LastError, rows.Data[0].LastError)
	require.Less(t, len(result.LastError), 160)
	require.NotContains(t, result.LastError, "secret")
	require.Contains(t, result.LastError, reason)
}

func TestSendRestrictionPausesBlastsOfOriginalAccount(t *testing.T) {
	for _, source := range []string{"ordinary", "scheduled"} {
		t.Run(source, func(t *testing.T) {
			scheduler, storage := newScheduleTestService(t, nil)
			repo := storage.(db.IChatStorageRepository)
			original := types.NewADJID("12025550100", 0, 2)
			replacement := types.NewADJID("12025550101", 0, 4)
			manager := whatsapp.NewDeviceManager(nil, nil, repo)
			slot, err := manager.CreateDevice(t.Context(), device.AddRequest{DeviceID: "device-a"})
			require.NoError(t, err)
			slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &original}})
			ctx := whatsapp.ContextWithDevice(t.Context(), slot)
			for _, id := range []string{"device-a", "sibling", "other"} {
				account := original.ToNonAD().String()
				if id == "other" {
					account = replacement.ToNonAD().String()
				}
				job := db.Blast{ID: id, DeviceID: id, Account: account, Name: "test", MessageType: "text", IntervalSeconds: 2}
				require.NoError(t, repo.CreateBlast(&job, []db.BlastRecipient{{Row: 2, Phone: "12025550123", Message: "test"}}))
			}
			base := NewSendService(repo)
			base.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) {
				return types.NewJID("12025550123", types.DefaultUserServer), nil
			}
			base.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
				slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &replacement}})
				return whatsmeow.SendResponse{}, fmt.Errorf("%w 463", whatsmeow.ErrServerReturnedError)
			}
			if source == "scheduled" {
				scheduler.base = base
				job := claimScheduleTestJob(t, scheduler, storage, newScheduleTestJob("job", "once", scheduleTestNow))
				err = scheduler.deliver(ctx, job)
			} else {
				_, err = base.SendText(ctx, send.MessageRequest{BaseRequest: send.BaseRequest{Phone: "12025550123"}, Message: "test"})
			}
			require.ErrorIs(t, err, pkgError.ErrWaReachoutTimelock)
			for id, want := range map[string]string{"device-a": "paused", "sibling": "paused", "other": "queued"} {
				job, err := repo.GetBlast(id, id)
				require.NoError(t, err)
				require.Equal(t, want, job.Status, id)
			}
		})
	}
}

type blastPauseCounter struct {
	db.IChatStorageRepository
	pauses int
}

type interruptedBlastStore struct {
	db.BlastRepository
	stop           context.CancelFunc
	writes         int
	failUntilDrain bool
}

type stopDuringClaimStore struct {
	db.BlastRepository
	stop context.CancelFunc
}

func (r stopDuringClaimStore) ClaimBlastRecipient(slot, id, mid string, now time.Time) (*db.BlastRecipient, error) {
	r.stop()
	return r.BlastRepository.ClaimBlastRecipient(slot, id, mid, now)
}

func TestBlastStopWhileClaimingReleasesUnsentRow(t *testing.T) {
	calls := 0
	s, ctx, req := blastFixture(t, blastFake{send: func(context.Context, send.MessageRequest) error {
		calls++
		return nil
	}}, 1)
	s.online = func(*whatsmeow.Client) bool { return true }
	worker, stop := context.WithCancel(t.Context())
	defer stop()
	s.repo = stopDuringClaimStore{s.repo, stop}
	b, err := s.Create(ctx, req)
	require.NoError(t, err)
	s.runDue(worker)
	s.writes.Wait()
	require.ErrorIs(t, worker.Err(), context.Canceled)
	require.Zero(t, calls)
	job, err := s.Get(ctx, b.ID)
	require.NoError(t, err)
	require.Equal(t, "queued", job.Status)
	require.Equal(t, 1, job.Pending)
}

func (r *interruptedBlastStore) FinishBlastRecipient(slot, id, mid, status, reason string, now time.Time) error {
	r.writes++
	if r.writes == 1 || r.failUntilDrain {
		// Shutdown arrives as the first attempt to store the outcome fails.
		r.stop()
		return errors.New("temporary SQLite failure")
	}
	return r.BlastRepository.FinishBlastRecipient(slot, id, mid, status, reason, now)
}

func TestBlastShutdownRetriesRestrictionWithoutResending(t *testing.T) {
	checkBlastShutdownRestriction(t, false)
}

func TestBlastShutdownQueuesRestrictionAfterGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { checkBlastShutdownRestriction(t, true) })
}

func checkBlastShutdownRestriction(t *testing.T, failUntilDrain bool) {
	t.Helper()
	var sends int
	s, ctx, req := blastFixture(t, blastFake{send: func(context.Context, send.MessageRequest) error {
		sends++
		return pkgError.ErrWaReachoutTimelock
	}}, 2)
	s.online = func(*whatsmeow.Client) bool { return true }
	worker, stop := context.WithCancel(t.Context())
	defer stop()
	repo := &interruptedBlastStore{BlastRepository: s.repo, stop: stop, failUntilDrain: failUntilDrain}
	s.repo = repo
	b, err := s.Create(ctx, req)
	require.NoError(t, err)
	s.runDue(worker)
	s.writes.Wait()
	// SQLite is available again for the last flush before restart.
	require.NoError(t, repo.FlushBlastPauses(t.Context()))
	require.NoError(t, repo.RecoverBlasts(s.now()))
	due, err := repo.DueBlasts(s.now().Add(time.Minute))
	require.NoError(t, err)
	require.Empty(t, due)
	job, err := s.Get(ctx, b.ID)
	require.NoError(t, err)
	require.Equal(t, "paused", job.Status)
	if failUntilDrain {
		require.GreaterOrEqual(t, repo.writes, 2)
		require.Equal(t, 1, job.Unknown)
	} else {
		require.Equal(t, 2, repo.writes)
		require.Equal(t, 1, job.Failed)
	}
	require.Equal(t, 1, job.Pending)
	require.Equal(t, 1, sends)
}

func (r *blastPauseCounter) PauseBlastsByAccount(account, reason string) error {
	r.pauses++
	return r.IChatStorageRepository.PauseBlastsByAccount(account, reason)
}

func TestBlastRestrictionOnlyPausesInFinish(t *testing.T) {
	s, ctx, req := blastFixture(t, nil, 2)
	repo := &blastPauseCounter{IChatStorageRepository: s.repo.(db.IChatStorageRepository)}
	slot, _ := whatsapp.DeviceFromContext(ctx)
	slot.SetChatStorage(repo)
	base := NewSendService(repo)
	base.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) {
		return types.NewJID(phone, types.DefaultUserServer), nil
	}
	base.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{}, fmt.Errorf("%w 463", whatsmeow.ErrServerReturnedError)
	}
	s.repo, s.base = repo, base
	s.online = func(*whatsmeow.Client) bool { return true }
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	s.runDue(ctx)
	s.writes.Wait()
	got, err := s.Get(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, "paused", got.Status)
	require.Equal(t, 1, got.Failed)
	require.Equal(t, 1, got.Pending)
	require.Zero(t, repo.pauses, "a separate pause could overwrite a concurrent resume")
}
