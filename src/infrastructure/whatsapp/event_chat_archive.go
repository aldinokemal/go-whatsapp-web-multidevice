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

// handleArchiveEvent stores the archive state and forwards it as chat.archive.
// The webhook is sent even when the chat is not in chat storage: the receiver
// may know the chat even if this device has not stored it yet.
func handleArchiveEvent(ctx context.Context, evt *events.Archive, deviceID string, chatStorageRepo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client) {
	handleArchive(ctx, evt, chatStorageRepo, client)

	// Deliveries of one device go out in event order, so an unarchive cannot
	// overtake the archive before it. The timeout starts once it is this
	// delivery's turn.
	chatArchiveWebhookQueue.Go(deviceID, func() {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardChatArchiveToWebhook(webhookCtx, evt, deviceID, client); err != nil {
			logrus.Errorf("Failed to forward chat archive event to webhook: %v", err)
		}
	})
}

// chatArchiveWebhookQueue orders chat.archive deliveries per device. The key is
// the device rather than the chat, because the same chat can arrive as a phone
// number JID in one event and as a LID in another.
var chatArchiveWebhookQueue = newOrderedWebhookQueue()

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

// chatArchiveTimestamp is when the change was made on the device, in UTC.
func chatArchiveTimestamp(evt *events.Archive) string {
	if evt != nil && !evt.Timestamp.IsZero() {
		return evt.Timestamp.UTC().Format(time.RFC3339)
	}

	return time.Now().UTC().Format(time.RFC3339)
}
