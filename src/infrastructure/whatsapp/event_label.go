package whatsapp

import (
	"context"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func isLabelAppState(evt *events.AppState) bool {
	if evt == nil || len(evt.Index) == 0 {
		return false
	}

	// Note: IndexLabelAssociationMessage (per-message label) is intentionally excluded.
	// Only chat-level associations and label edits are forwarded.
	return evt.Index[0] == appstate.IndexLabelEdit || evt.Index[0] == appstate.IndexLabelAssociationChat
}

// A removal patch can clear both the PN and LID. whatsmeow emits a SET
// event for each with the same millisecond timestamp. Pair only opposite
// spellings on the same client. Storage still processes each mutation.
type labelRemovalKey struct {
	client      *whatsmeow.Client
	chat, label string
	timestamp   int64
}

type labelRemoval struct {
	fromLID, ignoredByHTTP bool
}

var labelRemovals sync.Map

func pairedLabelRemoval(client *whatsmeow.Client, evt *events.AppState, payload map[string]any, ignoredByHTTP bool) (paired, firstIgnored bool) {
	if client == nil || evt.GetTimestamp() <= 0 || evt.LabelAssociationAction.GetLabeled() {
		return false, false
	}
	chat, _ := payload["chat_id"].(string)
	if chat == "" {
		return false, false
	}
	key := labelRemovalKey{client, chat, evt.Index[1], evt.GetTimestamp()}
	_, fromLID := payload["chat_lid"]
	// Webhook goroutines may run in either order. Keep the first spelling
	// only for the webhook processing window.
	value, loaded := labelRemovals.LoadOrStore(key, labelRemoval{fromLID, ignoredByHTTP})
	if !loaded {
		time.AfterFunc(30*time.Second, func() { labelRemovals.Delete(key) })
		return false, false
	}
	first := value.(labelRemoval)
	return first.fromLID != fromLID, first.ignoredByHTTP
}

func forwardLabelAppStateToWebhook(ctx context.Context, evt *events.AppState, deviceID string, client *whatsmeow.Client) error {
	eventName, payload := buildLabelAppStatePayload(ctx, evt, client)
	if eventName == "" {
		return nil
	}

	body := map[string]any{
		"event":     eventName,
		"timestamp": labelAppStateTimestamp(evt),
		"payload":   payload,
	}
	if deviceID != "" {
		body["device_jid"] = deviceID
	}
	var opts webhookOptions
	if eventName == EventTypeLabelAssociation {
		// The first spelling already reached the socket. HTTP may still
		// need the PN spelling when the first one matched an @lid filter.
		paired, firstIgnored := pairedLabelRemoval(client, evt, payload, shouldIgnoreWebhookJID(body))
		if paired && !firstIgnored {
			return nil
		}
		opts.skipWebSocket = paired
	}

	return forwardPayload(ctx, body, eventName, opts)
}

func buildLabelAppStatePayload(ctx context.Context, evt *events.AppState, client *whatsmeow.Client) (string, map[string]any) {
	if evt == nil || evt.SyncActionValue == nil || len(evt.Index) == 0 {
		return "", nil
	}

	switch evt.Index[0] {
	case appstate.IndexLabelEdit:
		if len(evt.Index) < 2 || evt.LabelEditAction == nil {
			return "", nil
		}

		payload := map[string]any{"label_id": evt.Index[1]}
		addLabelEditActionFields(payload, evt.LabelEditAction)

		return EventTypeLabelEdit, payload
	case appstate.IndexLabelAssociationChat:
		if len(evt.Index) < 3 || evt.LabelAssociationAction == nil {
			return "", nil
		}

		payload := map[string]any{
			"label_id": evt.Index[1],
			"labeled":  evt.LabelAssociationAction.GetLabeled(),
		}
		addLabelChatFields(ctx, client, payload, evt.Index[2])

		return EventTypeLabelAssociation, payload
	default:
		return "", nil
	}
}

func addLabelEditActionFields(payload map[string]any, action *waSyncAction.LabelEditAction) {
	if action.Name != nil {
		payload["name"] = action.GetName()
	}
	if action.Color != nil {
		payload["color"] = action.GetColor()
	}
	if action.PredefinedID != nil {
		payload["predefined_id"] = action.GetPredefinedID()
	}
	if action.Deleted != nil {
		payload["deleted"] = action.GetDeleted()
	}
	if action.OrderIndex != nil {
		payload["order_index"] = action.GetOrderIndex()
	}
	if action.IsActive != nil {
		payload["is_active"] = action.GetIsActive()
	}
	if action.Type != nil {
		payload["type"] = action.GetType().String()
	}
	if action.IsImmutable != nil {
		payload["is_immutable"] = action.GetIsImmutable()
	}
	if action.MuteEndTimeMS != nil {
		payload["mute_end_time_ms"] = action.GetMuteEndTimeMS()
	}
}

func addLabelChatFields(ctx context.Context, client *whatsmeow.Client, payload map[string]any, rawJID string) {
	jid, err := types.ParseJID(rawJID)
	if err != nil {
		payload["chat_id"] = rawJID

		return
	}

	addChatJIDFields(ctx, client, payload, jid)
}

// addChatJIDFields sets chat_id to the chat JID without device suffix, resolved
// from LID to phone number when possible. A LID chat also keeps chat_lid; when
// it cannot be resolved, chat_id stays the LID.
func addChatJIDFields(ctx context.Context, client *whatsmeow.Client, payload map[string]any, jid types.JID) {
	chatJID := jid.ToNonAD()
	if chatJID.Server == "lid" {
		payload["chat_lid"] = chatJID.String()
		if client != nil {
			chatJID = NormalizeJIDFromLID(ctx, chatJID, client).ToNonAD()
		}
	}

	payload["chat_id"] = chatJID.String()
}

func labelAppStateTimestamp(evt *events.AppState) string {
	if ts := evt.GetTimestamp(); ts > 0 {
		return time.UnixMilli(ts).UTC().Format(time.RFC3339)
	}

	return time.Now().UTC().Format(time.RFC3339)
}
