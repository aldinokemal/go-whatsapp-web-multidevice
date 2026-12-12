package whatsapp

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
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
const restSendDestinationKey = "rest_send_destination"

// Chatwoot buffers each multipart POST in memory. Excess files go through
// the existing retry worker with just their staged path in the queue.
var restFileUploads = make(chan struct{}, 2)

type restSendMirrorKey struct{}

// ContextForChatwootRESTSend opts the two REST handlers into mirroring and
// pins the sending session before the WhatsApp call. Agent replies and
// scheduled dispatches use the same send service with their own context.
func ContextForChatwootRESTSend(ctx context.Context) context.Context {
	device, _ := DeviceFromContext(ctx)
	if config.ChatwootForwardRESTSends && config.ChatwootEnabled && device != nil && ChatwootReceivesMessages() {
		if sender := device.eventDevice(device.GetClient()); sender != nil && sender.JID() != "" {
			return context.WithValue(ContextWithDevice(ctx, sender), restSendMirrorKey{}, sender)
		}
	}
	return ctx
}

// A slot can be rebound to another destination between delivery attempts. A
// fingerprint survives queue serialization without storing URLs or credentials.
func restMirrorDestination(slot string, route *chatwoot.ResolvedConfig) string {
	if route == nil || route.Client == nil || !route.Client.IsConfigured() || (route.ConfigID != 0 && route.DeviceID != slot) {
		return ""
	}
	cw := route.Client
	identity := fmt.Sprintf("%d/%d/%d/%s", route.ConfigID, cw.AccountID, cw.InboxID, cw.BaseURL)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}

// Both live events and REST mirrors carry the slot separately from the account
// JID used for storage. Pre-v10 queue entries used device_id for the JID.
func chatwootEventSlot(payload map[string]any) (slot string, rest bool) {
	if slot, _ = payload[restSendSlotKey].(string); slot != "" {
		return slot, true
	}
	if _, current := payload["device_jid"]; current {
		slot, _ = payload["device_id"].(string)
	}
	return slot, false
}

func resolveChatwootMessageRoute(ctx context.Context, deviceID string, payload map[string]any) (context.Context, *chatwoot.ResolvedConfig, error) {
	slot, rest := chatwootEventSlot(payload)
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
	if instance == nil || instance.ID() != slot || instance.JID() == "" {
		return ctx, nil, errors.New("original Chatwoot forwarding slot is unavailable")
	}
	if instance.JID() != deviceID {
		logrus.Warn("Chatwoot: dropping event because the slot now belongs to another WhatsApp account")
		return ctx, nil, nil
	}
	resolved, err := getChatwootClientFn(slot)
	if err != nil {
		return ctx, nil, err
	}
	if !rest {
		// The registry also accepts a JID as an identifier. A different slot's
		// JID may equal our slot ID, but it must not receive this event.
		if resolved != nil && resolved.ConfigID != 0 && resolved.DeviceID != slot {
			return ctx, nil, nil
		}
		return ContextWithDevice(ctx, instance), resolved, nil
	}
	want, _ := payload[restSendDestinationKey].(string)
	if want == "" || restMirrorDestination(slot, resolved) != want {
		logrus.Warn("Chatwoot: dropping REST mirror because its original destination is unavailable or has changed")
		return ctx, nil, nil
	}
	return ContextWithDevice(ctx, instance), resolved, nil
}

// PrepareRESTSendMirror stages an acknowledged send while REST still owns the
// request. The writer invokes the mirror after attempting local storage.
func PrepareRESTSendMirror(ctx context.Context, recipient types.JID, msg *waE2E.Message, sent whatsmeow.SendResponse, file []byte) func() {
	device, _ := ctx.Value(restSendMirrorKey{}).(*DeviceInstance)
	if device == nil || sent.ID == "" || recipient.Server == types.BroadcastServer ||
		recipient.Server == types.NewsletterServer || utils.IsSystemBroadcastJID(recipient.String()) {
		return nil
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
	if chatwootPayloadExcluded(data, config.ChatwootIgnoreJids) {
		return nil
	}
	// A transient lookup failure gets one more try after the history write.
	destination, err := bindRESTMirror(device.ID())
	if err != nil && !chatwoot.Retryable(err) || err == nil && destination == "" {
		return nil
	}
	payload := map[string]any{
		"event": EventTypeMessage, "device_jid": device.JID(), "payload": data,
		restSendSlotKey: device.ID(), restSendDestinationKey: destination,
	}
	var path string
	if doc != nil {
		// Stage before returning to REST. Neither a slow POST nor a queued
		// delivery should retain the request's uploaded bytes.
		stored, err := utils.StoreMediaBytes(config.PathStorages, doc, file)
		if err != nil {
			logrus.Errorf("Chatwoot: cannot stage sent document %s: %v", data["id"], utils.MediaErrorForLog(err))
			return nil
		}
		path = stored.MediaPath
		data["document"] = map[string]any{"path": path, "filename": strings.Clone(doc.GetFileName())}
	}
	return func() {
		if destination == "" {
			if destination, _ = bindRESTMirror(device.ID()); destination == "" {
				if path != "" {
					removeStagedRESTDocument(path)
				}
				return
			}
			payload[restSendDestinationKey] = destination
		}
		if path != "" {
			select {
			case restFileUploads <- struct{}{}:
				defer func() { <-restFileUploads }()
			default:
				if !enqueueChatwootForwardRetry(device.GetChatStorage(), device.JID(), EventTypeMessage, payload, errors.New("REST file uploads busy")) {
					removeStagedRESTDocument(path)
				}
				return
			}
		}
		ctx, cancel := context.WithTimeout(ContextWithDevice(context.Background(), device), 30*time.Second)
		defer cancel()
		if queued := forwardToChatwoot(ctx, payload, EventTypeMessage); !queued && path != "" {
			removeStagedRESTDocument(path)
		}
	}
}

func bindRESTMirror(slot string) (string, error) {
	route, err := getChatwootClientFn(slot)
	if err != nil {
		logrus.Warnf("Chatwoot: cannot bind REST mirror to the sending inbox: %v", utils.MediaErrorForLog(err))
		return "", err
	}
	return restMirrorDestination(slot, route), nil
}

func removeStagedRESTDocument(path string) {
	if err := os.Remove(path); err != nil {
		logrus.Warnf("Chatwoot: cannot remove staged document: %v", utils.MediaErrorForLog(err))
	}
}
