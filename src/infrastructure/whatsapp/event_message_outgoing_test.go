package whatsapp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestForwardSentMessageDuringRemoteLogout(t *testing.T) {
	quietLog(t)
	got := captureDeviceWebhooks(t)
	original := config.WhatsappWebhookIncludeOutgoing
	config.WhatsappWebhookIncludeOutgoing = true
	t.Cleanup(func() { config.WhatsappWebhookIncludeOutgoing = original })

	jid := types.NewADJID("12025550101", 0, 7)
	device := newTestStoreDevice(newTestSQLStore(t), jid, "sales")
	require.NoError(t, device.Save(t.Context()))
	client := whatsmeow.NewClient(device, nil)
	slot := NewDeviceInstance("sales", client, nil)
	ctx := ContextWithDevice(t.Context(), slot.PairedSender())
	hook := PrepareOutgoingWebhook(ctx, slot)
	msg := &waE2E.Message{Conversation: proto.String("acknowledged")}
	resp := whatsmeow.SendResponse{ID: "sent", Timestamp: time.Now()}
	done := make(chan error, 1)
	go func() { done <- device.Delete(t.Context()) }()
	require.NoError(t, hook.ForwardSentMessage(ctx, client, mentionPhone, msg, resp))
	require.NoError(t, <-done)
	delivered := recvWebhook(t, got)
	assert.Equal(t, jid.ToNonAD().String(), delivered.body["device_jid"])
	payload := delivered.body["payload"].(map[string]any)
	assert.Equal(t, jid.ToNonAD().String(), payload["from"])
	assert.Equal(t, "sales", payload["sender_display_name"])
}

func TestOutgoingWebhookRequiresRegisteredSlot(t *testing.T) {
	// No device record is different from a registered slot inheriting
	// the global URL. Never send to global when the slot is missing.
	slot := NewDeviceInstance("gone", mentionClient(), deviceEventConfigRepo{})
	require.Nil(t, PrepareOutgoingWebhook(t.Context(), slot))
}

func TestForwardSentMessage(t *testing.T) {
	quietLog(t)
	got := captureDeviceWebhooks(t)
	original := config.WhatsappWebhookIncludeOutgoing
	t.Cleanup(func() { config.WhatsappWebhookIncludeOutgoing = original })

	client := mentionClient()
	hook := PrepareOutgoingWebhook(t.Context(), NewDeviceInstance("sales", client, nil))
	msg := &waE2E.Message{Conversation: proto.String("hello from the API")}
	resp := whatsmeow.SendResponse{ID: "3EB0API", Timestamp: time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)}

	config.WhatsappWebhookIncludeOutgoing = false
	require.NoError(t, hook.ForwardSentMessage(context.Background(), client, mentionPhone, msg, resp))
	select {
	case delivered := <-got:
		t.Fatalf("expected no webhook while the option is off, got %v", delivered.body)
	default:
	}

	config.WhatsappWebhookIncludeOutgoing = true
	require.NoError(t, hook.ForwardSentMessage(context.Background(), client, mentionPhone, msg, resp))
	delivered := recvWebhook(t, got)
	assert.Equal(t, "message", delivered.body["event"])
	assert.Equal(t, "2026-12-10T08:00:00Z", delivered.body["timestamp"], "timestamp sits at the top level like every other event")
	payload := delivered.body["payload"].(map[string]any)
	assert.Equal(t, "3EB0API", payload["id"])
	assert.Equal(t, true, payload["is_from_me"])
	assert.Equal(t, "api", payload["source"])
	assert.Equal(t, mentionPhone.String(), payload["chat_id"])
	assert.Equal(t, "hello from the API", payload["body"])
}

func TestRawMessageIsOptInAndSharedWithWebsocket(t *testing.T) {
	quietLog(t)
	got := captureDeviceWebhooks(t)
	origRaw, origSubscribed := config.WhatsappWebhookIncludeRaw, wsSubscribedFn
	t.Cleanup(func() { config.WhatsappWebhookIncludeRaw, wsSubscribedFn = origRaw, origSubscribed })

	client := mentionClient()
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance("sales", client, nil))
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: mentionPhone, Sender: mentionPhone},
			ID:            "MSG-RAW",
			Timestamp:     time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:          proto.String("from an ad"),
			JPEGThumbnail: []byte{1, 2, 3},
			ContextInfo:   &waE2E.ContextInfo{ConversionSource: proto.String("FB_Ads")},
		}},
	}

	require.NoError(t, forwardMessageToWebhook(ctx, client, evt))
	assert.NotContains(t, recvWebhook(t, got).body["payload"], "raw", "raw is off by default")

	config.WhatsappWebhookIncludeRaw = true
	wsSubscribedFn = func(slot, event string) bool { return slot == "sales" && event == EventTypeMessage }
	go func() { _ = forwardMessageToWebhook(ctx, client, evt) }()
	msg := recvBroadcast(t)
	delivered := recvWebhook(t, got)
	webhookBody, err := json.Marshal(delivered.body)
	require.NoError(t, err)
	assert.JSONEq(t, string(webhookBody), string(msg.Result.(json.RawMessage)), "/ws carries the webhook body")

	var body struct {
		Payload struct {
			Raw struct {
				Info    map[string]any `json:"info"`
				Message struct {
					ExtendedTextMessage map[string]any `json:"extendedTextMessage"`
				} `json:"message"`
			} `json:"raw"`
		} `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(webhookBody, &body))
	assert.Equal(t, "MSG-RAW", body.Payload.Raw.Info["ID"])
	assert.Equal(t, mentionPhone.String(), body.Payload.Raw.Info["Chat"])
	text := body.Payload.Raw.Message.ExtendedTextMessage
	assert.Equal(t, "from an ad", text["text"])
	assert.Equal(t, "AQID", text["JPEGThumbnail"])
	assert.Equal(t, map[string]any{"conversionSource": "FB_Ads"}, text["contextInfo"])
}
