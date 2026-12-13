package usecase

import (
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func blastFixture(t *testing.T, sender send.ISendUsecase, count int) (*BlastService, context.Context, send.BlastRequest) {
	t.Helper()
	_, repo := newScheduleTestService(t, nil)
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	jid := types.NewJID("15550000000", types.DefaultUserServer)
	inst := whatsapp.NewDeviceInstance("slot-a", &whatsmeow.Client{Store: &store.Device{ID: &jid}}, nil)
	dm.AddDevice(inst)
	s := NewBlastService(repo.(db.BlastRepository), sender, dm, t.TempDir())
	s.now = func() time.Time { return scheduleTestNow }
	var csv strings.Builder
	csv.WriteString("phone,name\n")
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&csv, "1555%07d,Person %d\n", i, i)
	}
	file, cleanup, err := utils.NewMultipartFile("recipients_csv", "people.csv", "text/csv", strings.NewReader(csv.String()))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	return s, whatsapp.ContextWithDevice(t.Context(), inst), send.BlastRequest{Name: "Greetings", MessageType: "text", Template: "Hi {{name}}", CSV: file}
}

func TestBlastPreviewAndCreate(t *testing.T) {
	s, ctx, req := blastFixture(t, nil, 20)
	p, err := s.Preview(ctx, req)
	require.NoError(t, err)
	require.Len(t, p.Previews, 3)
	require.Equal(t, 38, p.EstimatedDurationSeconds)
	list, err := s.List(ctx, send.BlastFilter{})
	require.NoError(t, err)
	require.Empty(t, list.Data)
	for _, n := range []int{-1, 0, 1, 61} {
		req.IntervalSeconds = &n
		_, err = s.Create(ctx, req)
		require.Error(t, err)
	}
	req.IntervalSeconds = nil
	ctx = whatsapp.ContextWithIdempotencyKey(ctx, "abc")
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 20, job.Pending)
	require.Equal(t, 2, job.IntervalSeconds)
	again, err := s.Create(ctx, req)
	require.NoError(t, err)
	require.Equal(t, job.ID, again.ID)
	req.Template = "changed"
	_, err = s.Create(ctx, req)
	require.ErrorAs(t, err, new(pkgError.IdempotencyKeyReusedError))
	page, err := s.Recipients(ctx, job.ID, send.BlastFilter{})
	require.NoError(t, err)
	require.Len(t, page.Data, 20)
	require.Equal(t, p.Previews[0].Message, page.Data[0].Message)
	other := whatsapp.ContextWithDevice(ctx, whatsapp.NewDeviceInstance("slot-b", nil, nil))
	_, err = s.Get(other, job.ID)
	require.ErrorIs(t, err, pkgError.ErrBlastNotFound)
	_, err = s.Recipients(other, job.ID, send.BlastFilter{})
	require.ErrorIs(t, err, pkgError.ErrBlastNotFound)
}

type blastFake struct {
	send.ISendUsecase
	send func(context.Context, send.MessageRequest) error
}

func (f blastFake) SendText(ctx context.Context, r send.MessageRequest) (send.GenericResponse, error) {
	return send.GenericResponse{MessageID: whatsapp.SendMessageIDFromContext(ctx)}, f.send(ctx, r)
}

func TestBlastPacingAndCancel(t *testing.T) {
	var calls int
	seen := map[string]bool{}
	s, ctx, req := blastFixture(t, blastFake{send: func(ctx context.Context, r send.MessageRequest) error {
		calls++
		id := whatsapp.SendMessageIDFromContext(ctx)
		require.NotEmpty(t, id)
		require.False(t, seen[id])
		seen[id] = true
		require.Equal(t, fmt.Sprintf("Hi Person %d", calls), r.Message)
		return nil
	}}, 20)
	now := scheduleTestNow
	s.now = func() time.Time { return now }
	b, err := s.Create(ctx, req)
	require.NoError(t, err)
	s.runDue(ctx)
	require.Zero(t, calls, "offline")
	s.online = func(*whatsmeow.Client) bool { return true }
	for i := 1; i <= 10; i++ {
		s.runDue(ctx)
		s.writes.Wait()
		now = now.Add(1999 * time.Millisecond)
		s.runDue(ctx)
		s.writes.Wait()
		require.Equal(t, i, calls)
		now = now.Add(time.Millisecond)
	}
	cancelled, err := s.Action(ctx, b.ID, "cancel")
	require.NoError(t, err)
	require.Equal(t, 10, cancelled.Sent)
	require.Equal(t, 10, cancelled.Cancelled)
	s.runDue(ctx)
	s.writes.Wait()
	require.Equal(t, 10, calls)
}

func TestBlastFailures(t *testing.T) {
	for _, tt := range []struct {
		err     error
		status  string
		unknown int
	}{
		{errors.New("bad recipient"), "running", 0},
		{whatsmeow.ErrMessageTimedOut, "running", 1},
		{pkgError.ErrWaReachoutTimelock, "paused", 0},
	} {
		s, ctx, req := blastFixture(t, blastFake{send: func(context.Context, send.MessageRequest) error { return tt.err }}, 2)
		s.online = func(*whatsmeow.Client) bool { return true }
		job, err := s.Create(ctx, req)
		require.NoError(t, err)
		s.runDue(ctx)
		s.writes.Wait()
		b, err := s.Get(ctx, job.ID)
		require.NoError(t, err)
		require.Equal(t, tt.status, b.Status)
		require.Equal(t, tt.unknown, b.Unknown)
		require.Equal(t, 1-tt.unknown, b.Failed)
	}
}

func TestBlastSlotLifecycle(t *testing.T) {
	t.Run("replaced before enqueue", func(t *testing.T) {
		s, ctx, req := blastFixture(t, nil, 1)
		s.manager.RemoveDevice("slot-a")
		s.manager.AddDevice(whatsapp.NewDeviceInstance("slot-a", whatsapp.ClientFromContext(ctx), nil))
		_, err := s.Create(ctx, req)
		require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	})
	t.Run("cannot purge a sending slot but cancel still works", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		s, ctx, req := blastFixture(t, blastFake{send: func(context.Context, send.MessageRequest) error {
			close(entered)
			<-release
			return nil
		}}, 3)
		s.online = func(*whatsmeow.Client) bool { return true }
		job, err := s.Create(ctx, req)
		require.NoError(t, err)
		s.runDue(ctx)
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("missing send")
		}
		slot, _ := whatsapp.DeviceFromContext(ctx)
		lockCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		unlock, lockErr := slot.LockLogin(lockCtx)
		if unlock != nil {
			unlock()
		}
		_, cancelErr := s.Action(ctx, job.ID, "cancel")
		close(release)
		s.writes.Wait()
		require.ErrorIs(t, lockErr, context.DeadlineExceeded)
		require.NoError(t, cancelErr)
		result, err := s.Get(ctx, job.ID)
		require.NoError(t, err)
		require.Equal(t, 1, result.Sent)
		require.Equal(t, 2, result.Cancelled)
		require.Equal(t, "cancelled", result.Status)
	})
	t.Run("account changed", func(t *testing.T) {
		s, ctx, req := blastFixture(t, nil, 2)
		job, err := s.Create(ctx, req)
		require.NoError(t, err)
		slot, _ := whatsapp.DeviceFromContext(ctx)
		jid := types.NewJID("12025550123", types.DefaultUserServer)
		slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &jid}})
		s.online = func(*whatsmeow.Client) bool { return true }
		s.runDue(ctx)
		s.writes.Wait()
		result, err := s.Get(ctx, job.ID)
		require.NoError(t, err)
		require.Equal(t, "paused", result.Status)
		require.Equal(t, 2, result.Pending)
		_, err = s.Action(ctx, job.ID, "resume")
		require.ErrorAs(t, err, new(pkgError.DeviceStateError))
	})
}

func TestBlastRejectsBadMediaEvenWithoutValidRows(t *testing.T) {
	s, ctx, req := blastFixture(t, nil, 0)
	req.MessageType = "video"
	file, cleanup, err := utils.NewMultipartFile("video", "bad.exe", "text/plain", strings.NewReader("not video"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	req.Media = file
	_, err = s.Preview(ctx, req)
	require.ErrorContains(t, err, "video type")
}

type blastMediaFake struct {
	send.ISendUsecase
	captions []string
}

func (f *blastMediaFake) capture(caption string, file *multipart.FileHeader) (send.GenericResponse, error) {
	data, err := utils.ReadMultipartFile(file)
	if err != nil {
		return send.GenericResponse{}, err
	}
	f.captions = append(f.captions, caption+":"+string(data))
	return send.GenericResponse{}, nil
}
func (f *blastMediaFake) SendImage(_ context.Context, r send.ImageRequest) (send.GenericResponse, error) {
	return f.capture(r.Caption, r.Image)
}
func (f *blastMediaFake) SendVideo(_ context.Context, r send.VideoRequest) (send.GenericResponse, error) {
	return f.capture(r.Caption, r.Video)
}
func (f *blastMediaFake) SendFile(_ context.Context, r send.FileRequest) (send.GenericResponse, error) {
	return f.capture(r.Caption, r.File)
}

func TestBlastScheduledMedia(t *testing.T) {
	for _, tc := range []struct{ kind, mime string }{{"image", "image/png"}, {"video", "video/mp4"}, {"file", "text/plain"}} {
		t.Run(tc.kind, func(t *testing.T) {
			fake := &blastMediaFake{}
			s, ctx, req := blastFixture(t, fake, 2)
			s.online = func(*whatsmeow.Client) bool { return true }
			now := scheduleTestNow
			s.now = func() time.Time { return now }
			file, cleanup, err := utils.NewMultipartFile(tc.kind, "sample", tc.mime, strings.NewReader("demo"))
			require.NoError(t, err)
			t.Cleanup(cleanup)
			req.MessageType = tc.kind
			req.Media = file
			req.ScheduledAt = now.Add(time.Hour).Format(time.RFC3339)
			_, err = s.Create(ctx, req)
			require.Error(t, err)
			req.Timezone = "Asia/Jakarta"
			p, err := s.Preview(ctx, req)
			require.NoError(t, err)
			require.NoDirExists(t, s.root)
			ctx = whatsapp.ContextWithIdempotencyKey(ctx, "key")
			b, err := s.Create(ctx, req)
			require.NoError(t, err)
			dir := filepath.Join(s.root, b.ID)
			require.DirExists(t, dir)
			s.runDue(ctx)
			s.writes.Wait()
			require.Empty(t, fake.captions)
			now = now.Add(time.Hour)
			replay, err := s.Create(ctx, req)
			require.NoError(t, err)
			require.Equal(t, b.ID, replay.ID)
			s.runDue(ctx)
			s.writes.Wait()
			require.Equal(t, []string{p.Previews[0].Message + ":demo"}, fake.captions)
			require.DirExists(t, dir)
			now = now.Add(2 * time.Second)
			s.runDue(ctx)
			s.writes.Wait()
			require.Equal(t, []string{"Hi Person 1:demo", "Hi Person 2:demo"}, fake.captions)
			require.NoDirExists(t, dir)
			result, err := s.Get(ctx, b.ID)
			require.NoError(t, err)
			require.Equal(t, "completed", result.Status)
			require.Equal(t, 2, result.Sent)
		})
	}
}

func TestBlastRestartDoesNotReplayInFlight(t *testing.T) {
	s, ctx, r := blastFixture(t, nil, 2)
	b, err := s.Create(ctx, r)
	require.NoError(t, err)
	first, err := s.repo.ClaimBlastRecipient("slot-a", b.ID, "pinned", s.now())
	require.NoError(t, err)
	require.NotNil(t, first)
	require.NoError(t, os.MkdirAll(filepath.Join(s.root, "orphan"), 0700))
	worker, cancel := context.WithCancel(ctx)
	defer cancel()
	done, err := s.Start(worker)
	require.NoError(t, err)
	cancel()
	<-done
	require.NoDirExists(t, filepath.Join(s.root, "orphan"))
	page, err := s.Recipients(ctx, b.ID, send.BlastFilter{})
	require.NoError(t, err)
	require.Equal(t, "unknown", page.Data[0].Status)
	require.Equal(t, "pinned", page.Data[0].MessageID)
	require.Equal(t, "pending", page.Data[1].Status)
}

func TestBlastInvalidRowStopsEntireQueue(t *testing.T) {
	s, ctx, r := blastFixture(t, nil, 4)
	csv, cleanup, err := utils.NewMultipartFile("recipients_csv", "batch.csv", "text/csv", strings.NewReader("phone,name\n12025550101,X\n12025550102,Y\n12025550103,Z\n12025550104,\n"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	r.CSV = csv
	p, err := s.Preview(ctx, r)
	require.NoError(t, err)
	require.Len(t, p.Previews, 3)
	require.Equal(t, 1, p.Invalid)
	_, err = s.Create(ctx, r)
	require.ErrorAs(t, err, new(pkgError.ValidationError))
	page, err := s.List(ctx, send.BlastFilter{})
	require.NoError(t, err)
	require.Empty(t, page.Data)
}
