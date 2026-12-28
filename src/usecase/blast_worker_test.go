package usecase

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestBlastDispatchRetainsWorkerMetadataDuringShutdown(t *testing.T) {
	type traceKey struct{}
	s, ctx, req := blastFixture(t, nil, 1)
	s.online = func(*whatsmeow.Client) bool { return true }
	ctx = whatsapp.ContextWithIdempotencyKey(ctx, "create-only")
	_, err := s.Create(ctx, req)
	require.NoError(t, err)
	worker, stop := context.WithCancel(context.WithValue(ctx, traceKey{}, "worker"))
	defer stop()
	var trace any
	var key string
	var sendErr error
	var bounded bool
	s.base = blastFake{send: func(attempt context.Context, _ send.MessageRequest) error {
		stop()
		trace = attempt.Value(traceKey{})
		key = whatsapp.IdempotencyKeyFromContext(attempt)
		sendErr = attempt.Err()
		_, bounded = attempt.Deadline()
		return sendErr
	}}
	s.runDue(worker)
	s.writes.Wait()
	require.Equal(t, "worker", trace)
	require.Empty(t, key)
	require.NoError(t, sendErr)
	require.True(t, bounded)
}

func TestBlastSendBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		sendErr      error
		calls        int
	}{
		{"login lost", "pending", nil, 0},
		{"lookup timeout", "failed", nil, 0},
		{"lookup disconnect", "pending", nil, 0},
		{"upload timeout", "failed", nil, 0},
		{"missing own JID", "pending", whatsmeow.ErrNotLoggedIn, 1},
		{"disconnected after dispatch", "unknown", whatsmeow.ErrNotConnected, 1},
		{"wrapped disconnect with assigned chat", "unknown", fmt.Errorf("send: %w", whatsmeow.ErrNotConnected), 1},
		{"disconnect awaiting ack", "unknown", &whatsmeow.DisconnectedError{Action: "message send"}, 1},
		{"write after disconnect", "unknown", fmt.Errorf("write: %w", net.ErrClosed), 1},
		{"retry frame", "unknown", socket.ErrSocketClosed, 1},
		{"timeout awaiting ack", "unknown", context.DeadlineExceeded, 1},
		{"explicit rejection", "failed", fmt.Errorf("%w 401", whatsmeow.ErrServerReturnedError), 1},
		{"ack", "sent", nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx, req := blastFixture(t, nil, 1)
			s.online = func(*whatsmeow.Client) bool { return true }
			base := NewSendService(s.repo.(db.IChatStorageRepository))
			s.base = base
			// Leave the real MustLogin on the disconnected fixture for the first case.
			if tc.name != "login lost" {
				base.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) {
					if tc.name == "lookup timeout" {
						return types.EmptyJID, context.DeadlineExceeded
					}
					if tc.name == "lookup disconnect" {
						return types.EmptyJID, fmt.Errorf("lookup: %w", &whatsmeow.DisconnectedError{Action: "info query"})
					}
					return utils.ParseJID(phone)
				}
			}
			if tc.name == "upload timeout" {
				file, cleanup, err := utils.NewMultipartFile("file", "note.txt", "text/plain", strings.NewReader("fixture"))
				require.NoError(t, err)
				t.Cleanup(cleanup)
				req.MessageType, req.Media = "file", file
				base.uploadMediaFn = func(context.Context, *whatsmeow.Client, whatsmeow.MediaType, []byte, types.JID) (whatsmeow.UploadResponse, error) {
					return whatsmeow.UploadResponse{}, context.DeadlineExceeded
				}
			}
			var ids []string
			base.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
				ids = append(ids, extra[0].ID)
				resp := whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: scheduleTestNow.Add(-time.Minute)}
				if tc.name == "wrapped disconnect with assigned chat" {
					resp.Chat = scopeMember
				}
				return resp, tc.sendErr
			}
			ctx = whatsapp.ContextWithIdempotencyKey(ctx, "create-only")
			job, err := s.Create(ctx, req)
			require.NoError(t, err)
			s.runDue(ctx)
			s.writes.Wait()
			base.Wait()
			rows, err := s.Recipients(ctx, job.ID, send.BlastFilter{})
			require.NoError(t, err)
			row := rows.Data[0]
			require.Equal(t, tc.status, row.Status)
			require.Len(t, ids, tc.calls)
			if tc.calls > 0 && tc.status != "pending" {
				require.Equal(t, row.MessageID, ids[0])
			}
			if tc.status == "pending" {
				require.Empty(t, row.MessageID)
			}
			if tc.status == "sent" {
				require.NotNil(t, row.SentAt)
				require.True(t, row.SentAt.Equal(scheduleTestNow))
			} else {
				require.Nil(t, row.SentAt)
			}
		})
	}
}

func TestBlastDisconnectDuringLIDLookup(t *testing.T) {
	s, ctx, req := blastFixture(t, nil, 1)
	slot, _ := whatsapp.DeviceFromContext(ctx)
	slot.SetClient(scheduledPollClient(t, types.NewADJID("15550000000", 0, 1)))
	s.online = func(*whatsmeow.Client) bool { return true }
	base := NewSendService(s.repo.(db.IChatStorageRepository))
	s.base = base
	base.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) {
		return utils.ParseJID(phone)
	}
	// The client loses connectivity after the phone lookup. Exercise real
	// SendMessage with an empty LID cache and no socket.
	var response whatsmeow.SendResponse
	var sendErr error
	base.sendMessage = func(c *whatsmeow.Client, ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		response, sendErr = c.SendMessage(ctx, to, msg, extra...)
		return response, sendErr
	}
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	s.runDue(ctx)
	s.writes.Wait()
	require.ErrorIs(t, sendErr, whatsmeow.ErrNotConnected)
	require.ErrorContains(t, sendErr, "to fill LID cache")
	require.NotEmpty(t, response.ID)
	require.True(t, response.Chat.IsEmpty())
	rows, err := s.Recipients(ctx, job.ID, send.BlastFilter{})
	require.NoError(t, err)
	require.Equal(t, "pending", rows.Data[0].Status)
	require.Empty(t, rows.Data[0].MessageID)
}

func TestBlastMentionLookupBudget(t *testing.T) {
	for _, distinct := range []bool{false, true} {
		t.Run(fmt.Sprintf("distinct=%t", distinct), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, ctx, req := blastFixture(t, nil, 1)
				s.online = func(*whatsmeow.Client) bool { return true }
				base := NewSendService(s.repo.(db.IChatStorageRepository))
				s.base = base
				req.Template = strings.Repeat("@20000 ", 15)
				if distinct {
					req.Template = ""
					for i := range 15 {
						req.Template += fmt.Sprintf("@%d ", 20000+i)
					}
				}
				lookups, sends := 0, 0
				base.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) {
					if strings.HasPrefix(phone, "2") {
						lookups++
						time.Sleep(10 * time.Second)
					}
					return utils.ParseJID(phone)
				}
				var mentions []string
				base.sendMessage = func(_ *whatsmeow.Client, ctx context.Context, _ types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
					sends++
					mentions = msg.GetExtendedTextMessage().GetContextInfo().GetMentionedJID()
					return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: s.now()}, ctx.Err()
				}
				job, err := s.Create(ctx, req)
				require.NoError(t, err)
				s.runDue(ctx)
				s.writes.Wait()
				base.Wait()
				got, err := s.Get(ctx, job.ID)
				require.NoError(t, err)
				if distinct {
					require.Less(t, lookups, 15)
					require.Zero(t, sends)
					require.Equal(t, 1, got.Failed)
				} else {
					require.Equal(t, 1, lookups)
					require.Equal(t, []string{"20000@s.whatsapp.net"}, mentions)
					require.Equal(t, 1, sends)
					require.Equal(t, 1, got.Sent)
				}
			})
		})
	}
}

func TestBlastDisconnectDuringClaim(t *testing.T) {
	calls := 0
	s, ctx, req := blastFixture(t, blastFake{send: func(context.Context, send.MessageRequest) error {
		calls++
		return nil
	}}, 2)
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	// The client was online at admission. Simulate remote logout racing
	// the worker's identity read and then a lost connection after claim.
	client := whatsapp.ClientFromContext(ctx)
	deleted := make(chan struct{})
	checks := 0
	s.online = func(*whatsmeow.Client) bool {
		checks++
		if checks == 1 {
			go func() { client.Store.ID = nil; close(deleted) }()
			return true
		}
		return false
	}
	s.runDue(ctx)
	s.writes.Wait()
	<-deleted
	summary, err := s.Get(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, 2, checks)
	require.Equal(t, 2, summary.Pending)
	require.Zero(t, summary.Unknown)
	require.Zero(t, summary.Sending)
	require.Zero(t, calls)
}

type staleBlastScan struct {
	db.BlastRepository
	candidate db.Blast
}

func (r staleBlastScan) DueBlasts(time.Time) ([]db.Blast, error) {
	return []db.Blast{r.candidate}, nil
}

func TestBlastClaimSkipsPurgedJob(t *testing.T) {
	fake := &blastMediaFake{}
	s, ctx, req := blastFixture(t, fake, 1)
	s.online = func(*whatsmeow.Client) bool { return true }
	ctx = whatsapp.ContextWithIdempotencyKey(ctx, "same-alias-and-key")
	queue := func(content string) send.Blast {
		file, cleanup, err := utils.NewMultipartFile("file", "note.txt", "text/plain", strings.NewReader(content))
		require.NoError(t, err)
		defer cleanup()
		req.MessageType, req.Media = "file", file
		b, err := s.Create(ctx, req)
		require.NoError(t, err)
		return b
	}
	original := queue("old")
	scan, err := s.repo.DueBlasts(s.now())
	require.NoError(t, err)
	require.Len(t, scan, 1)
	require.NoError(t, s.repo.(db.IChatStorageRepository).PurgeDeviceData("slot-a"))
	stale := ctx
	other := whatsapp.NewDeviceInstance("slot-a", whatsapp.ClientFromContext(ctx), nil)
	s.manager.RemoveDevice("slot-a")
	s.manager.AddDevice(other)
	ctx = whatsapp.ContextWithDevice(ctx, other)
	replacement := queue("new")
	require.NotEqual(t, original.ID, replacement.ID)
	_, err = s.Recipients(stale, replacement.ID, send.BlastFilter{})
	require.ErrorIs(t, err, pkgError.ErrBlastNotFound)
	_, err = s.Action(stale, replacement.ID, "cancel")
	require.ErrorIs(t, err, pkgError.ErrBlastNotFound)
	repo := s.repo
	s.repo = staleBlastScan{s.repo, scan[0]}
	s.runDue(ctx)
	s.writes.Wait()
	require.Empty(t, fake.captions)
	s.repo = repo
	s.runDue(ctx)
	s.writes.Wait()
	require.Equal(t, []string{"Hi Person 1:new"}, fake.captions)
}

func TestBlastReconnectDoesNotBlockOtherAccounts(t *testing.T) {
	delivered := make(chan string, 2)
	s, ctx, req := blastFixture(t, blastFake{send: func(ctx context.Context, _ send.MessageRequest) error {
		slot, _ := whatsapp.DeviceFromContext(ctx)
		delivered <- slot.ID()
		return nil
	}}, 1)
	_, err := s.Create(ctx, req)
	require.NoError(t, err)
	second := types.NewADJID("12025550111", 0, 2)
	other := whatsapp.NewDeviceInstance("slot-b", &whatsmeow.Client{Store: &store.Device{ID: &second}}, nil)
	s.manager.AddDevice(other)
	s.now = func() time.Time { return scheduleTestNow.Add(time.Second) }
	_, err = s.Create(whatsapp.ContextWithDevice(ctx, other), req)
	require.NoError(t, err)
	blocked := whatsapp.ClientFromContext(ctx)
	release := make(chan struct{})
	checking := make(chan struct{})
	s.online = func(c *whatsmeow.Client) bool {
		if c == blocked {
			close(checking)
			<-release
			return false
		}
		return true
	}
	done := make(chan struct{})
	go func() { defer close(done); s.runDue(ctx); s.writes.Wait() }()
	defer func() { close(release); <-done }()
	select {
	case <-checking:
	case <-time.After(3 * time.Second):
		t.Fatal("reconnect was not checked")
	}
	enqueueCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err = s.Create(enqueueCtx, req)
	require.NoError(t, err, "enqueue on a reconnecting slot should not wait for the dial")
	select {
	case slot := <-delivered:
		require.Equal(t, "slot-b", slot)
	case <-time.After(3 * time.Second):
		t.Fatal("ready account waited for another account's reconnect")
	}
}
