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
	"go.mau.fi/whatsmeow/proto/waCommon"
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
	hook := PrepareOutgoingWebhook(t.Context(), slot)
	require.NotNil(t, hook)
	require.Nil(t, hook.policy)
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

func TestRawMessageIsOptInAndUnwrapped(t *testing.T) {
	quietLog(t)
	got := captureDeviceWebhooks(t)
	original := config.WhatsappWebhookIncludeRaw
	t.Cleanup(func() { config.WhatsappWebhookIncludeRaw = original })

	client := mentionClient()
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance("sales", client, nil))
	text := &waE2E.ExtendedTextMessage{
		Text:          proto.String("from an ad"),
		JPEGThumbnail: []byte{1, 2, 3},
		ContextInfo:   &waE2E.ContextInfo{ConversionSource: proto.String("FB_Ads")},
	}
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: mentionPhone, Sender: mentionPhone},
			ID:            "MSG-RAW",
			Timestamp:     time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC),
		},
		// API sends reach the webhook still wrapped.
		Message: &waE2E.Message{ViewOnceMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ExtendedTextMessage: text}}},
	}

	require.NoError(t, forwardMessageToWebhook(ctx, client, evt))
	assert.NotContains(t, recvWebhook(t, got).body["payload"], "raw", "raw is off by default")

	config.WhatsappWebhookIncludeRaw = true
	require.NoError(t, forwardMessageToWebhook(ctx, client, evt))
	delivered, err := json.Marshal(recvWebhook(t, got).body)
	require.NoError(t, err)
	var body struct {
		Payload struct {
			Raw struct {
				Info    map[string]any            `json:"info"`
				Message map[string]map[string]any `json:"message"`
			} `json:"raw"`
		} `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(delivered, &body))
	assert.Equal(t, "MSG-RAW", body.Payload.Raw.Info["ID"])
	assert.Equal(t, mentionPhone.String(), body.Payload.Raw.Info["Chat"])
	assert.NotContains(t, body.Payload.Raw.Message, "viewOnceMessage")
	inner := body.Payload.Raw.Message["extendedTextMessage"]
	assert.Equal(t, "from an ad", inner["text"])
	assert.Equal(t, "AQID", inner["JPEGThumbnail"])
	assert.Equal(t, map[string]any{"conversionSource": "FB_Ads"}, inner["contextInfo"])
}

func TestRawMessageLeavesOutSenderKeys(t *testing.T) {
	keys := &waE2E.SenderKeyDistributionMessage{
		GroupID:                             proto.String("120363000000000001@g.us"),
		AxolotlSenderKeyDistributionMessage: []byte("sender key"),
	}
	for _, tc := range []struct {
		name string
		msg  *waE2E.Message
		want string
	}{
		{"sender key only", &waE2E.Message{SenderKeyDistributionMessage: keys}, `{}`},
		{"fast ratchet only", &waE2E.Message{FastRatchetKeySenderKeyDistributionMessage: keys}, `{}`},
		{"both with text", &waE2E.Message{
			Conversation:                               proto.String("hi"),
			SenderKeyDistributionMessage:               keys,
			FastRatchetKeySenderKeyDistributionMessage: keys,
		}, `{"conversation":"hi"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := proto.Clone(tc.msg)
			raw := rawMessagePayload(&events.Message{Message: tc.msg})

			assert.JSONEq(t, tc.want, string(raw["message"].(json.RawMessage)))
			assert.True(t, proto.Equal(original, tc.msg), "the event's own message stays intact")
		})
	}
}

func TestRawMessageKeepsTheAssociatedChildEnvelope(t *testing.T) {
	msg := &waE2E.Message{
		SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String("120363000000000001@g.us")},
		MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{
			AssociationType:  waE2E.MessageAssociation_MOTION_PHOTO.Enum(),
			ParentMessageKey: &waCommon.MessageKey{ID: proto.String("PARENT")},
			MessageIndex:     proto.Int32(1),
		}},
		AssociatedChildMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
			SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String("120363000000000001@g.us")},
			VideoMessage:                 &waE2E.VideoMessage{Caption: proto.String("clip")},
		}},
	}

	raw := rawMessagePayload(&events.Message{Message: msg})

	assert.JSONEq(t, `{
		"messageContextInfo": {"messageAssociation": {
			"associationType": "MOTION_PHOTO", "parentMessageKey": {"ID": "PARENT"}, "messageIndex": 1
		}},
		"associatedChildMessage": {"message": {"videoMessage": {"caption": "clip"}}}
	}`, string(raw["message"].(json.RawMessage)))
}
