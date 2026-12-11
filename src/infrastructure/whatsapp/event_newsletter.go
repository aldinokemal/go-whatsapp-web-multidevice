package whatsapp

import (
	"context"
	"time"

	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// handleNewsletterJoin handles when you join/subscribe to a newsletter
func handleNewsletterJoin(ctx context.Context, evt *events.NewsletterJoin, deviceID string, client *whatsmeow.Client) {
	log.Infof("Joined newsletter %s", evt.ID)

	go func(e *events.NewsletterJoin) {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardNewsletterJoinToWebhook(webhookCtx, e, deviceID); err != nil {
			logrus.Errorf("Failed to forward newsletter join to webhook: %v", err)
		}
	}(evt)
}

// handleNewsletterLeave handles when you leave/unsubscribe from a newsletter
func handleNewsletterLeave(ctx context.Context, evt *events.NewsletterLeave, deviceID string, client *whatsmeow.Client) {
	log.Infof("Left newsletter %s (role: %s)", evt.ID, evt.Role)

	go func(e *events.NewsletterLeave) {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardNewsletterLeaveToWebhook(webhookCtx, e, deviceID); err != nil {
			logrus.Errorf("Failed to forward newsletter leave to webhook: %v", err)
		}
	}(evt)
}

// handleNewsletterLiveUpdate handles new messages in newsletters
func handleNewsletterLiveUpdate(ctx context.Context, evt *events.NewsletterLiveUpdate, deviceID string, client *whatsmeow.Client) {
	log.Infof("Newsletter %s: %d new message(s)", evt.JID, len(evt.Messages))

	go func(e *events.NewsletterLiveUpdate) {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardNewsletterLiveUpdateToWebhook(webhookCtx, e, deviceID); err != nil {
			logrus.Errorf("Failed to forward newsletter live update to webhook: %v", err)
		}
	}(evt)
}

// handleNewsletterMuteChange handles newsletter mute setting changes
func handleNewsletterMuteChange(ctx context.Context, evt *events.NewsletterMuteChange, deviceID string, client *whatsmeow.Client) {
	log.Infof("Newsletter %s mute changed to: %s", evt.ID, evt.Mute)

	go func(e *events.NewsletterMuteChange) {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardNewsletterMuteChangeToWebhook(webhookCtx, e, deviceID); err != nil {
			logrus.Errorf("Failed to forward newsletter mute change to webhook: %v", err)
		}
	}(evt)
}

// Webhook forwarding functions

func forwardNewsletterJoinToWebhook(ctx context.Context, evt *events.NewsletterJoin, deviceID string) error {
	payload := map[string]any{
		"newsletter_id": evt.ID.String(),
	}
	if evt.ThreadMeta.Name.Text != "" {
		payload["name"] = evt.ThreadMeta.Name.Text
	}
	if evt.ThreadMeta.Description.Text != "" {
		payload["description"] = evt.ThreadMeta.Description.Text
	}

	body := map[string]any{
		"event":     EventTypeNewsletterJoined,
		"payload":   payload,
		"timestamp": time.Now().Format(time.RFC3339),
	}
	if deviceID != "" {
		body["device_jid"] = deviceID
	}

	return forwardPayloadToConfiguredWebhooks(ctx, body, EventTypeNewsletterJoined)
}

func forwardNewsletterLeaveToWebhook(ctx context.Context, evt *events.NewsletterLeave, deviceID string) error {
	payload := map[string]any{
		"newsletter_id": evt.ID.String(),
		"role":          string(evt.Role),
	}

	body := map[string]any{
		"event":     EventTypeNewsletterLeft,
		"payload":   payload,
		"timestamp": time.Now().Format(time.RFC3339),
	}
	if deviceID != "" {
		body["device_jid"] = deviceID
	}

	return forwardPayloadToConfiguredWebhooks(ctx, body, EventTypeNewsletterLeft)
}

func forwardNewsletterLiveUpdateToWebhook(ctx context.Context, evt *events.NewsletterLiveUpdate, deviceID string) error {
	return forwardPayloadToConfiguredWebhooks(ctx, newsletterLiveUpdateBody(evt, deviceID), EventTypeNewsletterMessage)
}

func newsletterLiveUpdateBody(evt *events.NewsletterLiveUpdate, deviceID string) map[string]any {
	messages := make([]map[string]any, 0, len(evt.Messages))
	for _, msg := range evt.Messages {
		// Live updates usually carry only counters: the server omits the
		// message ID, type and timestamp, so leave them out instead of
		// sending empty strings and a zero time.
		m := map[string]any{
			"server_id": msg.MessageServerID,
		}
		if msg.MessageID != "" {
			m["message_id"] = string(msg.MessageID)
		}
		if msg.Type != "" {
			m["type"] = msg.Type
		}
		if !msg.Timestamp.IsZero() {
			m["timestamp"] = msg.Timestamp.Format(time.RFC3339)
		}
		if msg.ViewsCount > 0 {
			m["views_count"] = msg.ViewsCount
		}
		if msg.ForwardsCount > 0 {
			m["forwards_count"] = msg.ForwardsCount
		}
		if len(msg.ReactionCounts) > 0 {
			m["reaction_counts"] = msg.ReactionCounts
		}
		messages = append(messages, m)
	}

	payload := map[string]any{
		"newsletter_id": evt.JID.String(),
		"messages":      messages,
	}

	body := map[string]any{
		"event":     EventTypeNewsletterMessage,
		"payload":   payload,
		"timestamp": evt.Time.Format(time.RFC3339),
	}
	if deviceID != "" {
		body["device_jid"] = deviceID
	}
	return body
}

func forwardNewsletterMuteChangeToWebhook(ctx context.Context, evt *events.NewsletterMuteChange, deviceID string) error {
	payload := map[string]any{
		"newsletter_id": evt.ID.String(),
		"mute":          string(evt.Mute),
	}

	body := map[string]any{
		"event":     EventTypeNewsletterMute,
		"payload":   payload,
		"timestamp": time.Now().Format(time.RFC3339),
	}
	if deviceID != "" {
		body["device_jid"] = deviceID
	}

	return forwardPayloadToConfiguredWebhooks(ctx, body, EventTypeNewsletterMute)
}
