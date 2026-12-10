package whatsapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/websocket"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// Webhook events for the account restrictions WhatsApp reports to a device. Without
// them a temporary ban only shows as a disconnected device, and a reach-out timelock
// only shows as failed sends.
const (
	EventTypeDeviceLoggedOut        = "device.logged_out"
	EventTypeDeviceTemporaryBan     = "device.temporary_ban"
	EventTypeDeviceReachoutTimelock = "device.reachout_timelock"
	EventTypeDevicePaired           = "device.paired"
	EventTypeDeviceConnected        = "device.connected"
	EventTypeDeviceDisconnected     = "device.disconnected"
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

func handleTemporaryBan(ctx context.Context, instance *DeviceInstance, evt *events.TemporaryBan) {
	logrus.Warnf("[TEMPORARY_BAN] Device %s: %s", instance.ID(), evt)

	payload := temporaryBanPayload(evt, time.Now())
	forwardDeviceEvent(ctx, EventTypeDeviceTemporaryBan, instance, payload)
	broadcastDeviceEvent("DEVICE_TEMPORARY_BAN", evt.String(), instance.ID(), payload)
}

func handleReachoutTimelock(ctx context.Context, instance *DeviceInstance, evt *events.NotifyAccountReachoutTimelock) {
	payload := reachoutTimelockPayload(evt)

	message := "Reach-out timelock lifted"
	if evt.IsActive {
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

// deviceBroadcastTimeout bounds how long a device event waits for the websocket hub,
// which writes to each browser in turn with no deadline.
var deviceBroadcastTimeout = 5 * time.Second

// broadcastDeviceEvent tells the websocket clients, adding the device_id the UI routes by.
// A hub stalled on a slow browser drops the message rather than holding the event loop.
func broadcastDeviceEvent(code, message, deviceID string, payload map[string]any) {
	result := make(map[string]any, len(payload)+1)
	for key, value := range payload {
		result[key] = value
	}
	result["device_id"] = deviceID

	select {
	case websocket.Broadcast <- websocket.BroadcastMessage{Code: code, Message: message, Result: result}:
	case <-time.After(deviceBroadcastTimeout):
		logrus.Warnf("Dropped websocket %s broadcast for device %s: the hub did not take it within %s", code, deviceID, deviceBroadcastTimeout)
	}
}

// forwardDeviceEvent sends a device event to the webhooks. The webhook config and session
// id come from the emitting slot and are read before this returns, because a remote logout
// clears its JID right after (keep-slot reset). Any lookup retry runs alongside delivery
// work in the background, without delaying the reset.
func forwardDeviceEvent(ctx context.Context, eventName string, instance *DeviceInstance, payload map[string]any) {
	body := map[string]any{
		"event":      eventName,
		"payload":    payload,
		"timestamp":  time.Now().Format(time.RFC3339),
		"session_id": instance.ID(),
	}
	if jid := instance.JID(); jid != "" {
		body["device_id"] = jid
	}
	repo, slotID := instance.GetChatStorage(), instance.ID()
	lookup := func(ctx context.Context) (*domainChatStorage.DeviceWebhookConfig, error) {
		return slotWebhookConfig(ctx, repo, slotID)
	}
	webhookConfig, lookupErr := lookup(context.WithoutCancel(ctx))
	if lookupErr == nil && webhookConfig == nil && len(config.WhatsappWebhook) == 0 {
		return // no device or global webhook: connection events are frequent, skip the goroutine
	}

	go func() {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if lookupErr != nil {
			webhookConfig, lookupErr = retryWebhookConfig(webhookCtx, lookupErr, lookup)
			if lookupErr != nil {
				logrus.Errorf("Failed to resolve webhook policy for %s: %v", eventName, lookupErr)
				return
			}
		}
		if err := forwardPayloadWithWebhookConfig(webhookCtx, body, eventName, webhookConfig); err != nil {
			logrus.Errorf("Failed to forward %s event to webhook: %v", eventName, err)
		}
	}()
}

// slotWebhookConfig uses the stable slot ID, which survives logout and re-pairing.
func slotWebhookConfig(ctx context.Context, repo domainChatStorage.IChatStorageRepository, slotID string) (*domainChatStorage.DeviceWebhookConfig, error) {
	if repo == nil {
		return nil, nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	webhookConfig, err := repo.GetDeviceWebhookConfig(lookupCtx, slotID)
	if err != nil {
		return nil, err
	}
	if webhookConfig == nil || webhookConfig.WebhookURL == nil || *webhookConfig.WebhookURL == "" {
		return nil, nil
	}
	return webhookConfig, nil
}
