package usecase

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestOutgoingWebhookPolicyAtDispatch(t *testing.T) {
	oldEnabled, oldURLs := config.WhatsappWebhookIncludeOutgoing, config.WhatsappWebhook
	t.Cleanup(func() { config.WhatsappWebhookIncludeOutgoing, config.WhatsappWebhook = oldEnabled, oldURLs })
	config.WhatsappWebhookIncludeOutgoing = true
	var received atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		received.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	config.WhatsappWebhook = []string{server.URL + "/global"}
	replacement, cleared, rotated := server.URL+"/new", "", "synthetic"
	for _, tc := range []struct {
		name  string
		patch chatstorage.DeviceWebhookPatch
		want  int32
	}{
		{"unchanged after logout", chatstorage.DeviceWebhookPatch{}, 1},
		{"new destination", chatstorage.DeviceWebhookPatch{WebhookURL: &replacement}, 0},
		{"removed destination", chatstorage.DeviceWebhookPatch{WebhookURL: &cleared}, 0},
		{"rotated credentials", chatstorage.DeviceWebhookPatch{WebhookSecret: &rotated}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received.Store(0)
			s, ctx, req := blastFixture(t, nil, 1)
			repo := s.repo.(chatstorage.IChatStorageRepository)
			s.manager = whatsapp.NewDeviceManager(nil, nil, repo)
			slot := whatsapp.NewDeviceInstance("sales", whatsmeow.NewClient(whatsapp.ClientFromContext(ctx).Store, nil), repo)
			require.NoError(t, s.manager.AddDevice(slot))
			_, err := repo.PatchDeviceWebhookConfig(ctx, slot.ID(), chatstorage.DeviceWebhookPatch{WebhookURL: &server.URL})
			require.NoError(t, err)
			ctx = whatsapp.ContextWithDevice(ctx, slot)
			account := slot.JID()
			ready := make(chan struct{})
			base := NewSendService(&gatedRESTMirrorStore{IChatStorageRepository: repo, ready: ready})
			base.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return utils.ParseJID(phone) }
			base.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
				return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: s.now()}, nil
			}
			s.base = base
			s.online = func(*whatsmeow.Client) bool { return true }
			t.Cleanup(base.Wait)
			unblock := sync.OnceFunc(func() { close(ready) })
			t.Cleanup(unblock)
			job, err := s.Create(ctx, req)
			require.NoError(t, err)
			s.runDue(t.Context())
			s.writes.Wait()
			rows, err := s.Recipients(ctx, job.ID, send.BlastFilter{})
			require.NoError(t, err)
			require.Len(t, rows.Data, 1)
			require.Equal(t, "sent", rows.Data[0].Status)
			// Let logout and a policy change overtake the blocked history
			// writer. A new account may already own the old slot.
			slot.TriggerLoggedOut()
			require.True(t, slot.GetClient() == nil)
			if tc.patch.WebhookURL == &replacement {
				slot.SetClient(whatsapp.ClientFromContext(scopeContext(scopeDeviceB)))
				require.NotEqual(t, account, slot.JID())
			}
			_, err = repo.PatchDeviceWebhookConfig(ctx, slot.ID(), tc.patch)
			require.NoError(t, err)
			unblock()
			base.Wait()
			require.Equal(t, tc.want, received.Load())
			msg, err := repo.GetMessageByIDAndDevice(account, rows.Data[0].MessageID)
			require.NoError(t, err)
			require.NotNil(t, msg)
		})
	}
}

func TestPurgeWaitsForBlastHistoryAndOutgoingWebhook(t *testing.T) {
	enabled := config.WhatsappWebhookIncludeOutgoing
	config.WhatsappWebhookIncludeOutgoing = true
	t.Cleanup(func() { config.WhatsappWebhookIncludeOutgoing = enabled })

	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	s, ctx, req := blastFixture(t, nil, 1)
	repo := s.repo.(chatstorage.IChatStorageRepository)
	s.manager = whatsapp.NewDeviceManager(nil, nil, repo)
	slot, err := s.manager.CreateDevice(ctx, device.AddRequest{DeviceID: "sales",
		DeviceWebhookConfig: &chatstorage.DeviceWebhookConfig{WebhookURL: &server.URL}})
	require.NoError(t, err)
	slot.SetClient(whatsmeow.NewClient(whatsapp.ClientFromContext(ctx).Store, nil))
	ctx = whatsapp.ContextWithDevice(ctx, slot)
	account := slot.JID()
	ready := make(chan struct{})
	sender := NewSendService(&gatedRESTMirrorStore{IChatStorageRepository: repo, ready: ready})
	sender.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return utils.ParseJID(phone) }
	var sentID string
	sender.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sentID = extra[0].ID
		return whatsmeow.SendResponse{ID: sentID, Timestamp: s.now()}, nil
	}
	s.base = sender
	s.online = func(*whatsmeow.Client) bool { return true }
	t.Cleanup(sender.Wait)
	releaseWrite := sync.OnceFunc(func() { close(ready) })
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseWrite)
	t.Cleanup(unblock)
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	s.runDue(t.Context())
	s.writes.Wait()
	result, err := s.Get(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, 1, result.Sent)

	// A purge must leave the slot intact while its acknowledged send still
	// owns the chat write or could resolve a webhook against that slot.
	assertBusy := func() {
		t.Helper()
		wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		require.ErrorIs(t, s.manager.PurgeDevice(wait, slot.ID()), context.DeadlineExceeded)
		require.NotNil(t, slot.GetClient())
	}
	assertBusy()
	releaseWrite()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("outgoing webhook did not run")
	}
	assertBusy()
	unblock()
	require.NoError(t, s.manager.PurgeDevice(ctx, slot.ID()))
	sender.Wait()
	message, err := repo.GetMessageByIDAndDevice(account, sentID)
	require.NoError(t, err)
	require.Nil(t, message)
}

func TestOutgoingWebhookBackpressure(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	enabled, urls := config.WhatsappWebhookIncludeOutgoing, config.WhatsappWebhook
	t.Cleanup(func() { config.WhatsappWebhookIncludeOutgoing, config.WhatsappWebhook = enabled, urls })
	config.WhatsappWebhookIncludeOutgoing, config.WhatsappWebhook = true, []string{server.URL}
	service := NewSendService(newScopeFixture(t).repo)
	t.Cleanup(service.Wait)
	t.Cleanup(unblock)
	require.NotNil(t, service.webhookSlots)
	service.webhookSlots = make(chan struct{}, 1)
	sends := 0
	service.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sends++
		if sends == 3 {
			panic("interrupted send")
		}
		if sends > 1 {
			return whatsmeow.SendResponse{}, errors.New("send failed")
		}
		return whatsmeow.SendResponse{ID: "first", Timestamp: time.Now()}, nil
	}
	ctx := scopeContext(scopeDeviceA)
	send := func(ctx context.Context) error {
		msg := &waE2E.Message{Conversation: proto.String("hello")}
		_, err := service.wrapSendMessage(ctx, whatsapp.ClientFromContext(ctx), scopeMember, msg, "hello")
		return err
	}
	require.NoError(t, send(ctx))
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("outgoing webhook never reached the receiver")
	}

	// A full pool must apply backpressure before WhatsApp can accept the send.
	keyed := whatsapp.ContextWithIdempotencyKey(ctx, "blocked-send")
	cancelled, cancel := context.WithCancel(keyed)
	cancel()
	require.ErrorIs(t, send(cancelled), context.Canceled)
	require.Equal(t, 1, sends)
	unblock()
	service.Wait()
	require.Empty(t, service.webhookSlots)

	// The cancelled request released the key, and a failed send frees its slot.
	retry, stop := context.WithTimeout(keyed, time.Second)
	defer stop()
	require.ErrorContains(t, send(retry), "send failed")
	require.Equal(t, 2, sends)
	require.Empty(t, service.webhookSlots)

	// Recovery at the API or worker boundary must not leak either reservation.
	require.PanicsWithValue(t, "interrupted send", func() { _ = send(retry) })
	require.Empty(t, service.webhookSlots)
	require.ErrorContains(t, send(retry), "send failed")
	require.Equal(t, 4, sends)
}
