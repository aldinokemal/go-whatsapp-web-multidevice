package whatsapp

import (
	"context"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

const eventTypeChatArchive = "chat.archive"

// handleArchiveEvent forwards the change as chat.archive and stores the archive
// state. The webhook is sent even when the chat is not in chat storage: the
// receiver may know the chat even if this device has not stored it yet.
func handleArchiveEvent(ctx context.Context, evt *events.Archive, deviceID string, chatStorageRepo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client) {
	go func(e *events.Archive, c *whatsmeow.Client) {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardChatArchiveToWebhook(webhookCtx, e, deviceID, c); err != nil {
			logrus.Errorf("Failed to forward chat archive event to webhook: %v", err)
		}
	}(evt, client)

	handleArchive(ctx, evt, chatStorageRepo, client)
}

func forwardChatArchiveToWebhook(ctx context.Context, evt *events.Archive, deviceID string, client *whatsmeow.Client) error {
	payload := buildChatArchivePayload(ctx, evt, client)
	if payload == nil {
		return nil
	}

	body := map[string]any{
		"event":     eventTypeChatArchive,
		"timestamp": chatArchiveTimestamp(evt),
		"payload":   payload,
	}
	if deviceID != "" {
		body["device_id"] = deviceID
	}

	return forwardPayloadToConfiguredWebhooks(ctx, body, eventTypeChatArchive)
}

// buildChatArchivePayload returns nil for events without an archive action,
// matching what handleArchive ignores.
//
// from_full_sync marks state replayed by a full app state sync rather than a
// change made on a device. whatsmeow only dispatches those events when
// Client.EmitAppStateEventsOnFullSync is enabled.
func buildChatArchivePayload(ctx context.Context, evt *events.Archive, client *whatsmeow.Client) map[string]any {
	if evt == nil || evt.Action == nil || evt.Action.Archived == nil {
		return nil
	}

	payload := map[string]any{
		"archived":       *evt.Action.Archived,
		"from_full_sync": evt.FromFullSync,
	}
	addChatJIDFields(ctx, client, payload, evt.JID)

	return payload
}

// chatArchiveTimeLayout is RFC3339 with milliseconds, the precision WhatsApp
// gives app state changes, so two changes of a chat in the same second still
// compare in order.
const chatArchiveTimeLayout = "2006-01-02T15:04:05.000Z07:00"

// chatArchiveTimestamp is when the change was made on the device, in UTC.
func chatArchiveTimestamp(evt *events.Archive) string {
	if evt != nil && !evt.Timestamp.IsZero() {
		return evt.Timestamp.UTC().Format(chatArchiveTimeLayout)
	}

	return time.Now().UTC().Format(chatArchiveTimeLayout)
}
