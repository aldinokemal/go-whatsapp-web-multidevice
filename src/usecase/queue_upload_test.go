package usecase

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
)

// Model a lost database response after a real commit, or a competing insert
// that only becomes visible after the initial idempotency lookup.
type queueUploadFault struct {
	db.IChatStorageRepository
	mode string
}

func (r *queueUploadFault) CreateBlast(b *db.Blast, rows []db.BlastRecipient) error {
	if err := r.IChatStorageRepository.CreateBlast(b, rows); err != nil {
		return err
	}
	return errors.New("commit response lost")
}

func (r *queueUploadFault) CreateScheduledSend(job *db.ScheduledSend) error {
	if err := r.IChatStorageRepository.CreateScheduledSend(job); err != nil {
		return err
	}
	return errors.New("commit response lost")
}

func (r *queueUploadFault) GetBlast(slot, id string) (*db.Blast, error) {
	switch r.mode {
	case "unreadable":
		return nil, errors.New("database unavailable")
	case "competing":
		r.mode = ""
		return nil, nil
	}
	return r.IChatStorageRepository.GetBlast(slot, id)
}

func (r *queueUploadFault) GetScheduledSend(slot, id string) (*db.ScheduledSend, error) {
	switch r.mode {
	case "unreadable":
		return nil, errors.New("database unavailable")
	case "competing":
		r.mode = ""
		return nil, nil
	}
	return r.IChatStorageRepository.GetScheduledSend(slot, id)
}

func TestBlastUploadSurvivesLostCommitResponse(t *testing.T) {
	for _, mode := range []string{"committed", "unreadable", "competing"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx, req := blastFixture(t, nil, 1)
			if mode != "unreadable" {
				ctx = whatsapp.ContextWithIdempotencyKey(ctx, "upload")
			}
			if mode == "competing" {
				createBlastAttachment(t, s, ctx, req)
			}
			repo := s.repo.(db.IChatStorageRepository)
			s.repo = &queueUploadFault{repo, mode}
			file, cleanup, err := utils.NewMultipartFile("file", "notice.txt", "text/plain", strings.NewReader("test"))
			require.NoError(t, err)
			defer cleanup()
			req.MessageType, req.Media = "file", file
			receipt, err := s.Create(ctx, req)
			if mode == "committed" {
				require.NoError(t, err)
				require.NotEmpty(t, receipt.ID)
			} else {
				require.Error(t, err)
			}
			jobs, _, err := repo.ListBlasts("slot-a", "", 10, 0)
			require.NoError(t, err)
			require.Len(t, jobs, 1)
			checkQueuedUpload(t, jobs[0].AssetJSON, filepath.Join(s.root, "*", "*", "attachment"))
		})
	}
}

func TestScheduleUploadSurvivesLostCommitResponse(t *testing.T) {
	for _, mode := range []string{"committed", "unreadable", "competing"} {
		t.Run(mode, func(t *testing.T) {
			s, repo := newScheduleTestService(t, nil)
			ctx := scheduleTestContext()
			if mode != "unreadable" {
				ctx = whatsapp.ContextWithIdempotencyKey(ctx, "upload")
			}
			file, cleanup, err := utils.NewMultipartFile("file", "notice.txt", "text/plain", strings.NewReader("test"))
			require.NoError(t, err)
			defer cleanup()
			req := send.FileRequest{BaseRequest: send.BaseRequest{Phone: "12025550101"}, File: file}
			opts := send.ScheduleOptions{ScheduledAt: scheduleTestNow.Add(time.Hour).Format(time.RFC3339), Timezone: "UTC"}
			enqueue := func() (send.GenericResponse, error) {
				return s.Create(ctx, "file", req.Phone, "report", opts, req, file)
			}
			if mode == "competing" {
				_, err := enqueue()
				require.NoError(t, err)
			}
			s.repo = &queueUploadFault{repo.(db.IChatStorageRepository), mode}
			receipt, err := enqueue()
			if mode == "unreadable" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.NotEmpty(t, receipt.ScheduleID)
			}
			jobs, err := repo.ListScheduledSends(db.ScheduledSendFilter{DeviceID: "device-a"})
			require.NoError(t, err)
			require.Len(t, jobs, 1)
			pattern := filepath.Join(s.mediaRoot, "scheduled", "*", "*", "attachment")
			if mode == "unreadable" {
				pattern = filepath.Join(s.mediaRoot, "scheduled", "*", "attachment")
			}
			checkQueuedUpload(t, jobs[0].AssetsJSON, pattern)
		})
	}
}

func checkQueuedUpload(t *testing.T, metadata, pattern string) {
	t.Helper()
	attachments, err := filepath.Glob(pattern)
	require.NoError(t, err)
	require.Len(t, attachments, 1)
	path, err := json.Marshal(attachments[0])
	require.NoError(t, err)
	require.Contains(t, metadata, string(path))
}
