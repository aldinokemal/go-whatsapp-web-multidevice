package usecase

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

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
}
