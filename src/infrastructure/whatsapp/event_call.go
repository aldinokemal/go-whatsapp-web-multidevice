package whatsapp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow/types"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types/events"
)

// handleCallOffer handles incoming call events and optionally auto-rejects them
func handleCallOffer(ctx context.Context, evt *events.CallOffer, chatStorageRepo domainChatStorage.IChatStorageRepository, deviceID string, client *whatsmeow.Client) {
	logrus.Infof("Incoming call from %s (CallID: %s)", evt.CallCreator.String(), evt.CallID)

	// Auto-reject call if configured, unless it is already over
	autoRejected := false
	if ended, _ := endedCallOffer(evt.Data); !ended && config.WhatsappAutoRejectCall {
		rejectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		if err := client.RejectCall(rejectCtx, evt.CallCreator, evt.CallID); err != nil {
			logrus.Errorf("Failed to reject call from %s: %v", evt.CallCreator.String(), err)
		} else {
			autoRejected = true
			logrus.Infof("Auto-rejected call from %s (CallID: %s)", evt.CallCreator.String(), evt.CallID)
		}
	}

	if chatStorageRepo != nil {
		if err := storeIncomingCall(ctx, chatStorageRepo, evt, autoRejected); err != nil {
			switch {
			case errors.Is(err, domainChatStorage.ErrMissingDeviceContext),
				errors.Is(err, domainChatStorage.ErrCallOfferMissingPeerJID):
				logrus.Warnf("Skipping incoming call persistence: %v", err)
			default:
				logrus.Errorf("Failed to persist incoming call: %v", err)
			}
		}
	}

	// Forward call event to webhook
	go func(e *events.CallOffer, c *whatsmeow.Client, rejected bool) {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardCallOfferToWebhook(webhookCtx, e, deviceID, c, rejected); err != nil {
			logrus.Errorf("Failed to forward call event to webhook: %v", err)
		}
	}(evt, client, autoRejected)
}

// endedCallOffer reports whether WhatsApp delivered the offer as the record of a call
// that is already over, by the same test as VoiceCalls.offer, and the reason if any.
// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/572b55e41a36c1f435a76599c2621a4f9a13fcba/wacore/src/stanza/call.rs#L135-L154
func endedCallOffer(offer *waBinary.Node) (ended bool, reason string) {
	if offer == nil {
		return false, ""
	}
	attrs := offer.AttrGetter()
	reason = attrs.OptionalString("terminate_reason")
	ended = reason != "" || attrs.OptionalString("is_call_ended") == "1"
	if hint, ok := offer.GetOptionalChildByTag("terminate_hint"); ended && ok {
		reason = cmp.Or(hint.AttrGetter().OptionalString("terminate_reason"), reason)
	}
	return ended, reason
}

// createCallOfferPayload creates a webhook payload for incoming call events
func createCallOfferPayload(ctx context.Context, evt *events.CallOffer, deviceID string, client *whatsmeow.Client, autoRejected bool) map[string]any {
	body := make(map[string]any)
	payload := make(map[string]any)

	// Add call details
	payload["call_id"] = evt.CallID
	senderJID := evt.CallCreator
	if senderJID.Server == "lid" {
		payload["from_lid"] = senderJID.ToNonAD().String()
	}
	normalizedSenderJID := NormalizeJIDFromLID(ctx, senderJID, client)
	payload["from"] = normalizedSenderJID.ToNonAD().String()
	addSenderDisplayName(ctx, client, payload, false, "")
	payload["auto_rejected"] = autoRejected
	if evt.Data != nil {
		if _, video := evt.Data.GetOptionalChildByTag("video"); video {
			payload["video"] = true
		}
	}
	if ended, reason := endedCallOffer(evt.Data); ended {
		payload["is_call_ended"] = true
		if reason != "" {
			payload["terminate_reason"] = reason
		}
	}

	// Add caller platform info if available
	if evt.RemotePlatform != "" {
		payload["remote_platform"] = evt.RemotePlatform
	}
	if evt.RemoteVersion != "" {
		payload["remote_version"] = evt.RemoteVersion
	}

	// Add group JID if this is a group call
	if !evt.GroupJID.IsEmpty() {
		payload["group_jid"] = evt.GroupJID.ToNonAD().String()
	}

	// Wrap in body structure
	body["event"] = EventTypeCallOffer
	body["timestamp"] = evt.Timestamp.Format(time.RFC3339)
	if deviceID != "" {
		body["device_jid"] = deviceID
	}
	body["payload"] = payload

	return body
}

// forwardCallOfferToWebhook forwards incoming call events to the configured webhook URLs
func forwardCallOfferToWebhook(ctx context.Context, evt *events.CallOffer, deviceID string, client *whatsmeow.Client, autoRejected bool) error {
	payload := createCallOfferPayload(ctx, evt, deviceID, client, autoRejected)
	return forwardPayloadToConfiguredWebhooks(ctx, payload, EventTypeCallOffer)
}

// createCallStatePayload creates the webhook body for a call accept, reject, or
// terminate. "from" is the caller, matching call.offer; "by" is who acted, which is
// this account when the call was answered or declined on another linked device.
// "by_device" is that party's linked device. The primary phone is device 0, which
// whatsmeow cannot tell apart from a JID without a device, so it is left out.
func createCallStatePayload(ctx context.Context, eventName string, meta types.BasicCallMeta, deviceID string, client *whatsmeow.Client) map[string]any {
	payload := map[string]any{"call_id": meta.CallID}
	if meta.CallCreator.Server == types.HiddenUserServer {
		payload["from_lid"] = meta.CallCreator.ToNonAD().String()
	}
	payload["from"] = NormalizeJIDFromLID(ctx, meta.CallCreator, client).ToNonAD().String()
	if !meta.From.IsEmpty() {
		payload["by"] = NormalizeJIDFromLID(ctx, meta.From, client).ToNonAD().String()
		if meta.From.Device != 0 {
			payload["by_device"] = meta.From.Device
		}
	}
	if !meta.GroupJID.IsEmpty() {
		payload["group_jid"] = meta.GroupJID.ToNonAD().String()
	}
	body := map[string]any{
		"event":     eventName,
		"timestamp": meta.Timestamp.Format(time.RFC3339),
		"payload":   payload,
	}
	if deviceID != "" {
		body["device_jid"] = deviceID
	}
	return body
}

// handleCallState forwards a call accept, reject, or terminate to the webhooks.
// extra holds the fields specific to the event.
func handleCallState(ctx context.Context, eventName string, meta types.BasicCallMeta, extra map[string]any, deviceID string, client *whatsmeow.Client) {
	logrus.Infof("Call %s from %s: %s", meta.CallID, meta.CallCreator.String(), eventName)
	go func() {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		body := createCallStatePayload(webhookCtx, eventName, meta, deviceID, client)
		payload := body["payload"].(map[string]any)
		for key, value := range extra {
			payload[key] = value
		}
		if err := forwardPayloadToConfiguredWebhooks(webhookCtx, body, eventName); err != nil {
			logrus.Errorf("Failed to forward %s event to webhook: %v", eventName, err)
		}
	}()
}

func callAcceptExtra(evt *events.CallAccept) map[string]any {
	extra := map[string]any{}
	if evt.RemotePlatform != "" {
		extra["remote_platform"] = evt.RemotePlatform
	}
	if evt.RemoteVersion != "" {
		extra["remote_version"] = evt.RemoteVersion
	}
	return extra
}

// callRejectExtra reads the reason from the node because whatsmeow's event has no
// field for it. A declined call carries none.
func callRejectExtra(evt *events.CallReject) map[string]any {
	if evt.Data == nil {
		return nil
	}
	reason := evt.Data.AttrGetter().OptionalString("reason")
	if reason == "" {
		return nil
	}
	return map[string]any{"reason": reason}
}

func callTerminateExtra(evt *events.CallTerminate) map[string]any {
	if evt.Reason == "" {
		return nil
	}
	return map[string]any{"reason": evt.Reason}
}

// storeIncomingCall stores an incoming call as a synthetic message row (media_type "call").
func storeIncomingCall(ctx context.Context, r domainChatStorage.MessageEventStore, evt *events.CallOffer, autoRejected bool) error {
	if evt == nil {
		return nil
	}

	ctx = effectiveStorageContext(ctx, r)
	client := ClientFromContext(ctx)
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return domainChatStorage.ErrMissingDeviceContext
	}

	deviceID := StorageDeviceID(ctx, client)

	var peerJID types.JID
	if !evt.GroupJID.IsEmpty() {
		peerJID = evt.GroupJID
	} else {
		peerJID = evt.From
	}
	if peerJID.IsEmpty() {
		return fmt.Errorf("%w (call_id=%q group_jid=%s from=%s)",
			domainChatStorage.ErrCallOfferMissingPeerJID,
			evt.CallID,
			evt.GroupJID.String(),
			evt.From.String(),
		)
	}

	normalizedChat := NormalizeJIDFromLID(ctx, peerJID, client)
	chatJID := normalizedChat.String()

	normalizedCreator := NormalizeJIDFromLID(ctx, evt.CallCreator, client)
	sender := normalizedCreator.ToNonAD().String()
	if sender == "" {
		sender = evt.CallCreator.ToNonAD().String()
	}

	chat := &domainChatStorage.Chat{DeviceID: deviceID, JID: chatJID, LastMessageTime: evt.Timestamp}
	if err := storeEventChat(ctx, r, chat, normalizedChat, normalizedCreator.User, "", false); err != nil {
		return err
	}

	meta := map[string]any{
		"call_id":       evt.CallID,
		"auto_rejected": autoRejected,
	}
	if evt.RemotePlatform != "" {
		meta["remote_platform"] = evt.RemotePlatform
	}
	if evt.RemoteVersion != "" {
		meta["remote_version"] = evt.RemoteVersion
	}
	if !evt.GroupJID.IsEmpty() {
		meta["group_jid"] = evt.GroupJID.ToNonAD().String()
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("failed to marshal call metadata: %w", err)
	}

	msgID := "call:" + evt.CallID
	if evt.CallID == "" {
		msgID = fmt.Sprintf("call:%d", evt.Timestamp.UnixNano())
	}

	message := &domainChatStorage.Message{
		ID:           msgID,
		ChatJID:      chatJID,
		DeviceID:     deviceID,
		Sender:       sender,
		Content:      "Incoming call",
		Timestamp:    evt.Timestamp,
		IsFromMe:     false,
		MediaType:    "call",
		CallMetadata: string(metaBytes),
	}
	return r.StoreMessage(message)
}
