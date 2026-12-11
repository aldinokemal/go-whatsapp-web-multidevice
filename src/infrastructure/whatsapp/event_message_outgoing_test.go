package whatsapp

import (
	"context"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestForwardSentMessage(t *testing.T) {
	quietLog(t)
	got := captureDeviceWebhooks(t)
	original := config.WhatsappWebhookIncludeOutgoing
	t.Cleanup(func() { config.WhatsappWebhookIncludeOutgoing = original })

	client := mentionClient()
	msg := &waE2E.Message{Conversation: proto.String("hello from the API")}
	resp := whatsmeow.SendResponse{ID: "3EB0API", Timestamp: time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)}

	config.WhatsappWebhookIncludeOutgoing = false
	require.NoError(t, ForwardSentMessage(context.Background(), client, mentionPhone, msg, resp))
	select {
	case delivered := <-got:
		t.Fatalf("expected no webhook while the option is off, got %v", delivered.body)
	default:
	}

	config.WhatsappWebhookIncludeOutgoing = true
	require.NoError(t, ForwardSentMessage(context.Background(), client, mentionPhone, msg, resp))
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
