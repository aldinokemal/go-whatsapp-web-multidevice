package whatsapp

import (
	"context"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// handleScheduledMessage forwards WhatsApp's notices about a message scheduled on
// a phone. The message itself arrives encrypted as soon as it is scheduled, as a
// conditionalRevealMessage. At the scheduled time the recipients get its key
// (reveal) and the sender's devices learn whether it went out (post).
func handleScheduledMessage(ctx context.Context, evt any, deviceID string, client *whatsmeow.Client) {
	startMessageTask(ctx, messageWebhookSlots, MessageWebhookTimeout, func(webhookCtx context.Context) {
		body := scheduledMessageBody(webhookCtx, evt, client)
		if body == nil {
			return
		}
		if deviceID != "" {
			body["device_jid"] = deviceID
		}
		if err := forwardPayloadToConfiguredWebhooks(webhookCtx, body, EventTypeMessageScheduled); err != nil {
			logrus.Errorf("Failed to forward scheduled message event to webhook: %v", err)
		}
	})
}

// scheduledMessageBody keeps the reveal key inside "raw", the opt-in field that
// already carries the other message secrets. Never log it.
func scheduledMessageBody(ctx context.Context, evt any, client *whatsmeow.Client) map[string]any {
	payload := map[string]any{}
	var at time.Time

	switch evt := evt.(type) {
	case *events.ScheduledMessageReveal:
		payload["action"] = "reveal"
		payload["reveal_key_id"] = evt.RevealKeyID
		if !evt.ScheduledTimestamp.IsZero() {
			payload["scheduled_at"] = evt.ScheduledTimestamp.UTC().Format(time.RFC3339)
		}
		addChatJIDFields(ctx, client, payload, evt.ChatJID)
		addJIDField(ctx, client, payload, "from", evt.SenderJID.String())
		at = evt.Mex.Timestamp
	case *events.ScheduledMessagePost:
		payload["action"] = "post"
		payload["reveal_key_id"] = evt.RevealKeyID
		payload["status"] = evt.Status
		addChatJIDFields(ctx, client, payload, evt.ChatJID)
		at = evt.Mex.Timestamp
	default:
		return nil
	}
	if at.IsZero() {
		at = time.Now()
	}
	if config.WhatsappWebhookIncludeRaw {
		payload["raw"] = evt
	}

	return map[string]any{
		"event":     EventTypeMessageScheduled,
		"timestamp": at.UTC().Format(time.RFC3339),
		"payload":   payload,
	}
}
