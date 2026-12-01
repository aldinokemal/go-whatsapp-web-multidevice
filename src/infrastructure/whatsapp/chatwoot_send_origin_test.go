package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

type companionRetryRepo struct {
	restSendRetryRepo
	failNext atomic.Bool
}

func (r *companionRetryRepo) EnqueueChatwootForwardEvent(event *chatstorage.ChatwootForwardEvent) error {
	if r.failNext.Swap(false) {
		return errors.New("temporary write failure")
	}
	return r.restSendRetryRepo.EnqueueChatwootForwardEvent(event)
}

func TestChatwootCompanionBeforeSendAcknowledgement(t *testing.T) {
	enabled, events, hooks := config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook
	resolve, submit := getChatwootClientFn, submitWebhookFn
	webhookEvents := config.WhatsappWebhookEvents
	t.Cleanup(func() {
		config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook = enabled, events, hooks
		getChatwootClientFn, submitWebhookFn = resolve, submit
		config.WhatsappWebhookEvents = webhookEvents
	})
	config.ChatwootEnabled, config.ChatwootEvents = true, []string{"message"}
	config.WhatsappWebhook = []string{"https://example.invalid/ordinary"}
	config.WhatsappWebhookEvents = []string{"message"}
	repo := &companionRetryRepo{restSendRetryRepo: restSendRetryRepo{queued: make(chan *chatstorage.ChatwootForwardEvent, 4)}}
	sender := companionInstance("support", "441111111112", 1)
	sibling := companionInstance("sales", "441111111112", 2)
	sender.SetChatStorage(repo)
	sibling.SetChatStorage(repo)
	ctx := ContextWithDevice(t.Context(), sender)
	siblingCtx := ContextWithDevice(t.Context(), sibling)
	client := sender.GetClient()
	to := types.NewJID("442222222223", types.DefaultUserServer)
	msg := &waE2E.Message{Conversation: proto.String("from REST")}
	var routeDisabled atomic.Bool
	getChatwootClientFn = func(id string) (*chatwoot.ResolvedConfig, error) {
		if id == sender.JID() {
			// Ordinary phone-originated messages reach the live resolver.
			return nil, errors.New("live phone event")
		}
		require.Equal(t, "support", id)
		if routeDisabled.Load() {
			return nil, nil
		}
		return &chatwoot.ResolvedConfig{ConfigID: 1, DeviceID: "support", Client: &chatwoot.Client{
			BaseURL: "https://example.invalid", APIToken: "test", AccountID: 1, InboxID: 2,
		}}, nil
	}
	var ordinary atomic.Int32
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *chatstorage.DeviceWebhookConfig) error {
		ordinary.Add(1)
		if _, exists := payload[restSendSlotKey]; exists {
			t.Error("Chatwoot slot leaked into the ordinary webhook")
		}
		return nil
	}
	copyEvent := func(id string) map[string]any {
		return map[string]any{"event": "message", "device_id": sender.JID(), "payload": map[string]any{
			"id": id, "chat_id": to.String(), "from": sender.JID(), "body": "from companion", "is_from_me": true,
		}}
	}
	for _, scenario := range []string{"timeout", "queue failure", "success", "disabled route"} {
		opts, finish := PrepareChatwootSend(WithChatwootRESTSend(ctx), client, to, msg, nil)
		require.Len(t, opts, 1)
		id := opts[0].ID
		payload := copyEvent(id)
		require.NoError(t, forwardPayloadToConfiguredWebhooks(siblingCtx, payload, EventTypeMessage))
		v, ok := chatwootSendOrigins.Load(chatwootSendKey{sender.JID(), id})
		require.True(t, ok)
		origin := v.(*chatwootSendOrigin)
		require.Eventually(t, func() bool {
			origin.mu.Lock()
			defer origin.mu.Unlock()
			return origin.fallback != nil
		}, time.Second, time.Millisecond)
		body := "from companion"
		switch scenario {
		case "timeout":
			finish(whatsmeow.SendResponse{}, whatsmeow.ErrMessageTimedOut)
		case "queue failure":
			repo.failNext.Store(true)
			finish(whatsmeow.SendResponse{ID: id}, nil)
		case "success":
			body = "from REST"
			// A re-pair between dispatch and ACK cannot move the storage owner.
			sender.SetChatStorage(nil)
			sender.SetClient(companionInstance("support", "449999999999", 1).GetClient())
			finish(whatsmeow.SendResponse{ID: id}, nil)
		case "disabled route":
			routeDisabled.Store(true)
			finish(whatsmeow.SendResponse{ID: id}, nil)
			require.Eventually(t, func() bool {
				origin.mu.Lock()
				defer origin.mu.Unlock()
				return origin.handled && !origin.pending
			}, time.Second, time.Millisecond)
			forwardToChatwoot(siblingCtx, payload, EventTypeMessage)
			require.Empty(t, repo.queued)
			continue
		}
		job := repo.nextEvent(t)
		require.Equal(t, sibling.JID(), job.DeviceID)
		sender.SetClient(client)
		sender.SetChatStorage(repo)
		require.Equal(t, id, job.WhatsAppMessageID)
		var stored map[string]any
		require.NoError(t, json.Unmarshal([]byte(job.PayloadJSON), &stored))
		require.Equal(t, sender.ID(), stored[restSendSlotKey])
		require.Equal(t, body, stored["payload"].(map[string]any)["body"])
		forwardToChatwoot(siblingCtx, payload, EventTypeMessage)
		require.Empty(t, repo.queued)
	}
	require.EqualValues(t, 4, ordinary.Load())

	// An agent reply already has a Chatwoot message, even if its WA ACK is lost.
	opts, finish := PrepareChatwootSend(WithChatwootReplySend(ctx), client, to, msg, []whatsmeow.SendRequestExtra{{ID: "callback-origin"}})
	require.Nil(t, finish)
	require.Equal(t, "callback-origin", opts[0].ID)
	forwardToChatwoot(siblingCtx, copyEvent(opts[0].ID), EventTypeMessage)
	require.Empty(t, repo.queued)

	// A plain device context (MCP or scheduled worker) preserves its options.
	opts, finish = PrepareChatwootSend(ctx, client, to, msg, nil)
	require.Nil(t, opts)
	require.Nil(t, finish)
	forwardToChatwoot(siblingCtx, copyEvent("from-phone"), EventTypeMessage)
	require.Equal(t, "from-phone", repo.nextEvent(t).WhatsAppMessageID)
}
