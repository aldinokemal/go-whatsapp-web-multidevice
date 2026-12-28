package whatsapp

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/websocket"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// Reasons sent with device.disconnected. Only connection_lost reconnects by itself.
const (
	disconnectConnectionLost = "connection_lost"
	disconnectStreamReplaced = "stream_replaced"
	disconnectConnectFailure = "connect_failure"
	disconnectClientOutdated = "client_outdated"
)

func pairedPayload(evt *events.PairSuccess) map[string]any {
	payload := map[string]any{"jid": evt.ID.ToNonAD().String()}
	if !evt.LID.IsEmpty() {
		payload["lid"] = evt.LID.ToNonAD().String()
	}
	if evt.Platform != "" {
		payload["platform"] = evt.Platform
	}
	if evt.BusinessName != "" {
		payload["business_name"] = evt.BusinessName
	}
	return payload
}

func disconnectedPayload(reason string, autoReconnect bool) map[string]any {
	return map[string]any{"reason": reason, "auto_reconnect": autoReconnect}
}

// reconnectsByItself mirrors whatsmeow's autoReconnect, which retries an unexpected
// close only for a paired client with auto-reconnect on.
func reconnectsByItself(client *whatsmeow.Client) bool {
	return client != nil && client.EnableAutoReconnect && client.Store != nil && client.Store.ID != nil
}

// qrPayload uses whatsmeow's QR channel event names as the status.
func qrPayload(item whatsmeow.QRChannelItem, sequence int64, now time.Time) map[string]any {
	payload := map[string]any{"status": item.Event, "sequence": sequence}
	if item.Event == whatsmeow.QRChannelEventCode {
		payload["qr_code"] = item.Code
		payload["expires_in_seconds"] = int64(item.Timeout / time.Second)
		payload["expires_at"] = now.Add(item.Timeout).UTC().Format(time.RFC3339)
	}
	return payload
}

// loginSequence orders device.qr and device.paired events. It starts from the clock so
// that a restart does not lower it, unless the clock was set back.
var loginSequence atomic.Int64

func init() { loginSequence.Store(time.Now().UnixMilli()) }

// ForwardLoginQR reports one QR channel item of client's login as device.qr, unless the
// slot has paired or replaced client: whatsmeow leaves unread items in the channel.
// The code is a pairing secret: never log it.
func ForwardLoginQR(ctx context.Context, instance *DeviceInstance, client *whatsmeow.Client, item whatsmeow.QRChannelItem) {
	sequence := loginSequence.Add(1) // before the snapshot, so a pairing that follows it gets a higher one
	device := instance.eventDevice(client)
	if device == nil || device.PairedSender() != nil {
		return
	}
	ctx = ContextWithDevice(ctx, device)
	body := publishDeviceEvent(ctx, EventTypeDeviceQR, device, qrPayload(item, sequence, time.Now()))
	// Waiting for the webhook config lookup would age the next code in the channel.
	go deliverDeviceEvent(ctx, EventTypeDeviceQR, device, body)
}

// qrLoginOver reports whether body is a device.qr event of a login that has paired or
// that its slot has replaced.
func qrLoginOver(ctx context.Context, body map[string]any) bool {
	emitter, _ := DeviceFromContext(ctx)
	if body["event"] != EventTypeDeviceQR || emitter == nil || emitter.sendOwner == nil {
		return false
	}
	slot := emitter.sendOwner
	return slot.GetClient() != emitter.GetClient() || slot.PairedSender() != nil
}

func connectFailurePayload(evt *events.ConnectFailure) map[string]any {
	payload := disconnectedPayload(disconnectConnectFailure, false)
	payload["code"] = int(evt.Reason)
	if evt.Message != "" {
		payload["message"] = evt.Message
	}
	return payload
}

// reasonText drops the "<code>: " prefix whatsmeow puts on its reason strings, since
// the code is sent in its own field.
func reasonText(code int, s string) string {
	return strings.TrimPrefix(s, fmt.Sprintf("%d: ", code))
}

func loggedOutPayload(evt *events.LoggedOut) map[string]any {
	return map[string]any{
		"code":       int(evt.Reason),
		"reason":     reasonText(int(evt.Reason), evt.Reason.String()),
		"on_connect": evt.OnConnect,
	}
}

func temporaryBanPayload(evt *events.TemporaryBan, now time.Time) map[string]any {
	payload := map[string]any{
		"code":               int(evt.Code),
		"reason":             reasonText(int(evt.Code), evt.Code.String()),
		"expires_in_seconds": int64(evt.Expire / time.Second),
	}
	if evt.Expire > 0 {
		payload["expires_at"] = now.Add(evt.Expire).UTC().Format(time.RFC3339)
	}
	return payload
}

func reachoutTimelockPayload(evt *events.NotifyAccountReachoutTimelock) map[string]any {
	payload := map[string]any{
		"is_active": evt.IsActive,
	}
	if evt.EnforcementType != "" {
		payload["enforcement_type"] = evt.EnforcementType
	}
	if !evt.TimeEnforcementEnds.IsZero() {
		payload["ends_at"] = evt.TimeEnforcementEnds.UTC().Format(time.RFC3339)
	}
	return payload
}

// A restored slot can retain its previous JID solely as a routing hint.
func queueRestrictedBlasts(instance *DeviceInstance, reason string) {
	account, _, _ := instance.Identity()
	if repo := instance.GetChatStorage(); repo != nil && account != "" {
		repo.QueueBlastPause(account, reason)
	}
}

func handleTemporaryBan(ctx context.Context, instance *DeviceInstance, evt *events.TemporaryBan) {
	logrus.Warnf("[TEMPORARY_BAN] Device %s: %s", instance.ID(), evt)

	payload := temporaryBanPayload(evt, time.Now())
	queueRestrictedBlasts(instance, "WhatsApp temporarily banned the account. Check the account before resuming.")
	forwardDeviceEvent(ctx, EventTypeDeviceTemporaryBan, instance, payload)
	broadcastDeviceEvent("DEVICE_TEMPORARY_BAN", evt.String(), instance.ID(), payload)
}

func handleReachoutTimelock(ctx context.Context, instance *DeviceInstance, evt *events.NotifyAccountReachoutTimelock) {
	payload := reachoutTimelockPayload(evt)

	message := "Reach-out timelock lifted"
	if evt.IsActive {
		queueRestrictedBlasts(instance, "WhatsApp restricted the account. Check the account before resuming.")
		message = "Reach-out timelock active: WhatsApp is restricting this account from starting new chats"
		if endsAt, ok := payload["ends_at"]; ok {
			message = fmt.Sprintf("%s until %s", message, endsAt)
		}
		logrus.Warnf("[REACHOUT_TIMELOCK] Device %s: %s (enforcement type %q)", instance.ID(), message, evt.EnforcementType)
	} else {
		logrus.Infof("[REACHOUT_TIMELOCK] Device %s: %s", instance.ID(), message)
	}

	forwardDeviceEvent(ctx, EventTypeDeviceReachoutTimelock, instance, payload)
	broadcastDeviceEvent("DEVICE_REACHOUT_TIMELOCK", message, instance.ID(), payload)
}

// NotifyDeviceEvent connects app and device usecases to the dashboard.
func NotifyDeviceEvent(code, message, deviceID string) {
	broadcastDeviceEvent(code, message, deviceID, nil)
}

// broadcastDeviceEvent notifies subscribers of one slot without delaying callers
// indefinitely if the websocket hub is unavailable.
func broadcastDeviceEvent(code, message, deviceID string, payload map[string]any) {
	result := make(map[string]any, len(payload)+1)
	for key, value := range payload {
		result[key] = value
	}
	result["device_id"] = deviceID

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if !websocket.Publish(ctx, websocket.BroadcastMessage{DeviceID: deviceID, Code: code, Message: message, Result: result}) {
		logrus.Warnf("Dropped websocket %s for device %s: hub unavailable", code, deviceID)
	}
}

// Delayed events can outlive their client. Keep the slot stable until the
// frame is queued. PublishEvent leaves network writes to the subscribers.
func publishWebSocketEvent(ctx context.Context, slotID, eventName string, body map[string]any) {
	if emitter, _ := DeviceFromContext(ctx); emitter != nil && emitter.sendOwner != nil {
		owner := emitter.sendOwner
		client := emitter.GetClient()
		owner.mu.RLock()
		defer owner.mu.RUnlock()
		if owner.client != client {
			return
		}
	}
	websocket.PublishEvent(slotID, eventName, body)
}

// forwardDeviceEvent sends a device event to the webhooks. The webhook config and session
// id come from the emitting slot and are read before this returns, because a remote logout
// clears its JID right after (keep-slot reset). Any lookup retry runs alongside delivery
// work in the background, without delaying the reset.
func forwardDeviceEvent(ctx context.Context, eventName string, instance *DeviceInstance, payload map[string]any) {
	deliverDeviceEvent(ctx, eventName, instance, publishDeviceEvent(ctx, eventName, instance, payload))
}

// publishDeviceEvent builds the event body and streams it to the subscribed sockets.
func publishDeviceEvent(ctx context.Context, eventName string, instance *DeviceInstance, payload map[string]any) map[string]any {
	body := map[string]any{
		"event":     eventName,
		"payload":   payload,
		"timestamp": time.Now().Format(time.RFC3339),
		"device_id": instance.ID(),
	}
	// Identity leaves out a previous account's JID while the slot waits for a new pairing.
	if jid, _, _ := instance.Identity(); jid != "" {
		body["device_jid"] = jid
	}
	publishWebSocketEvent(ctx, instance.ID(), eventName, body)
	return body
}

func deliverDeviceEvent(ctx context.Context, eventName string, instance *DeviceInstance, body map[string]any) {
	repo, slotID := instance.GetChatStorage(), instance.ID()
	webhookConfig, lookupErr := slotWebhookConfig(context.WithoutCancel(ctx), repo, slotID, false)
	if lookupErr == nil && webhookConfig == nil && len(config.WhatsappWebhook) == 0 {
		return // no device or global webhook: connection events are frequent, skip the goroutine
	}

	go func() {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if lookupErr != nil {
			webhookConfig, lookupErr = retryWebhookConfig(webhookCtx, lookupErr, func(ctx context.Context) (*domainChatStorage.DeviceWebhookConfig, error) {
				return slotWebhookConfig(ctx, repo, slotID, true)
			})
			if lookupErr != nil {
				logrus.Errorf("Failed to resolve webhook policy for %s: %v", eventName, lookupErr)
				return
			}
		}
		if qrLoginOver(ctx, body) {
			return // possibly during the lookup
		}
		if err := forwardPayloadWithWebhookConfig(webhookCtx, body, eventName, webhookConfig); err != nil {
			logrus.Errorf("Failed to forward %s event to webhook: %v", eventName, err)
		}
	}()
}

// slotWebhookConfig uses the stable slot ID, which survives logout and re-pairing.
func slotWebhookConfig(ctx context.Context, repo domainChatStorage.IChatStorageRepository, slotID string, requireRecord bool) (*domainChatStorage.DeviceWebhookConfig, error) {
	if repo == nil {
		return nil, nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	webhookConfig, err := repo.GetDeviceWebhookConfig(lookupCtx, slotID)
	if err != nil {
		return nil, err
	}
	// A missing row after a failed lookup can mean the slot was deleted.
	// Do not switch its event to global URLs after losing the original policy.
	if requireRecord && webhookConfig == nil {
		return nil, errMissingWebhookDevice
	}
	// A list of only separators has no URL: treat it as unset so the device's headers never reach global URLs.
	if len(getWebhookURLsFromConfig(webhookConfig)) == 0 {
		return nil, nil
	}
	return webhookConfig, nil
}
