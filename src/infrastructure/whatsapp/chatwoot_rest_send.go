package whatsapp

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const restSendSlotKey = "rest_send_slot"

// Chatwoot buffers each multipart POST in memory. Excess files go through
// the existing retry worker with just their staged path in the queue.
var restFileUploads = make(chan struct{}, 2)

type restSendMirrorKey struct{}

// ContextForChatwootRESTSend opts the two REST handlers into mirroring and
// pins the sending session before the WhatsApp call. Agent replies and
// scheduled dispatches use the same send service with their own context.
func ContextForChatwootRESTSend(ctx context.Context, device *DeviceInstance) context.Context {
	if config.ChatwootForwardRESTSends && config.ChatwootEnabled && device != nil && ChatwootReceivesMessages() {
		if sender := device.eventDevice(device.GetClient()); sender != nil && sender.JID() != "" {
			return context.WithValue(ContextWithDevice(ctx, sender), restSendMirrorKey{}, sender)
		}
	}
	return ContextWithDevice(ctx, device)
}

// REST mirrors carry the slot separately from the account JID used for storage.
// Per-device configs can be created before pairing, with only the slot populated.
func resolveChatwootMessageRoute(ctx context.Context, deviceID string, payload map[string]any) (context.Context, *chatwoot.ResolvedConfig, error) {
	slot, _ := payload[restSendSlotKey].(string)
	if slot == "" {
		route, err := getChatwootClientFn(deviceID)
		return ctx, route, err
	}
	instance, _ := DeviceFromContext(ctx)
	// A retry can arrive through a sibling companion sharing the bare JID.
	// Look up the original slot and verify it still owns the sending account.
	if dm := GetDeviceManager(); dm != nil {
		instance, _ = dm.GetDevice(slot)
		if instance != nil {
			instance = instance.eventDevice(instance.GetClient())
		}
	}
	if instance == nil || instance.ID() != slot || instance.JID() != deviceID {
		return ctx, nil, nil
	}
	resolved, err := getChatwootClientFn(slot)
	if resolved != nil && resolved.ConfigID != 0 && resolved.DeviceID != slot {
		return ctx, nil, nil
	}
	return ContextWithDevice(ctx, instance), resolved, err
}

// MirrorRESTSendToChatwoot forwards an acknowledged text or document only to
// Chatwoot. The uploaded file bytes already belong to the send usecase.
func MirrorRESTSendToChatwoot(ctx context.Context, recipient types.JID, msg *waE2E.Message, sent whatsmeow.SendResponse, file []byte) {
	device, _ := ctx.Value(restSendMirrorKey{}).(*DeviceInstance)
	if device == nil || sent.ID == "" || recipient.Server == types.BroadcastServer ||
		recipient.Server == types.NewsletterServer || utils.IsSystemBroadcastJID(recipient.String()) {
		return
	}

	// Fiber may recycle form strings as soon as the handler returns. Only the
	// message text, quote and document metadata need to survive that boundary.
	body := utils.BuildEventMessage(&events.Message{Message: msg})
	doc := msg.GetDocumentMessage()
	content := body.Text
	if doc != nil {
		content = doc.GetCaption()
	}
	data := map[string]any{
		"id": strings.Clone(sent.ID), "is_from_me": true, "timestamp": sent.Timestamp.Format(time.RFC3339),
		"body": strings.Clone(replaceLIDMentions(ctx, device.GetClient(), content)),
	}
	if body.RepliedId != "" {
		data["replied_to_id"] = strings.Clone(body.RepliedId)
		data["quoted_body"] = strings.Clone(body.QuotedMessage)
	}
	// Build the identity fields before detaching, including the LID whatsmeow
	// may have used for an API request addressed to a phone number.
	sender, _ := types.ParseJID(device.JID())
	event := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: recipient, Sender: sender}}}
	buildFromFields(ctx, device.GetClient(), event, data)
	addChatwootIdentityAliases(data, sent.Chat, sent.Sender, types.EmptyJID, types.EmptyJID)
	if chatwootPayloadExcluded(data) {
		return
	}
	payload := map[string]any{"event": EventTypeMessage, "device_id": device.JID(), restSendSlotKey: device.ID(), "payload": data}
	var path string
	if doc != nil {
		_, route, err := resolveChatwootMessageRoute(ctx, device.JID(), payload)
		if err == nil && (route == nil || route.Client == nil || !route.Client.IsConfigured()) {
			return
		}
		// Stage before returning to REST. Neither a slow POST nor a queued
		// delivery should retain the request's uploaded bytes.
		stored, err := utils.StoreMediaBytes(config.PathStorages, doc, file)
		if err != nil {
			logrus.Errorf("Chatwoot: cannot stage sent document %s: %v", data["id"], utils.MediaErrorForLog(err))
			return
		}
		path = stored.MediaPath
		data["document"] = map[string]any{"path": path, "filename": strings.Clone(doc.GetFileName())}
		select {
		case restFileUploads <- struct{}{}:
		default:
			if !enqueueChatwootForwardRetry(device.GetChatStorage(), device.JID(), EventTypeMessage, payload, errors.New("REST file uploads busy")) {
				removeStagedRESTDocument(path)
			}
			return
		}
	}
	go func() {
		if path != "" {
			defer func() { <-restFileUploads }()
		}
		ctx, cancel := context.WithTimeout(ContextWithDevice(context.Background(), device), 30*time.Second)
		defer cancel()
		if queued := forwardToChatwoot(ctx, payload, EventTypeMessage); !queued && path != "" {
			removeStagedRESTDocument(path)
		}
	}()
}

func removeStagedRESTDocument(path string) {
	if err := os.Remove(path); err != nil {
		logrus.Warnf("Chatwoot: cannot remove staged document: %v", utils.MediaErrorForLog(err))
	}
}
