package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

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
		s.removeAssets(job.ID)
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
