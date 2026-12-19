package whatsapp

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type deliveredWebhook struct {
	url  string
	body map[string]any
}

// captureDeviceWebhooks sends webhooks to a stub instead of the network, with one global
// URL, no per-device config and no device ID lookup, and restores the globals afterwards.
func captureDeviceWebhooks(t *testing.T) <-chan deliveredWebhook {
	t.Helper()
	origURLs, origEvents := config.WhatsappWebhook, config.WhatsappWebhookEvents
	origSubmit, origStorage, origDeviceID := submitWebhookFn, webhookStorageForTest, deviceIDForJIDFn
	t.Cleanup(func() {
		config.WhatsappWebhook, config.WhatsappWebhookEvents = origURLs, origEvents
		submitWebhookFn, webhookStorageForTest, deviceIDForJIDFn = origSubmit, origStorage, origDeviceID
	})

	config.WhatsappWebhook = []string{"https://global.example.test/webhook"}
	config.WhatsappWebhookEvents = nil
	webhookStorageForTest = func(string) (*domainChatStorage.DeviceRecord, error) { return nil, nil }
	deviceIDForJIDFn = func(string) string { return "" }

	got := make(chan deliveredWebhook, 4)
	submitWebhookFn = func(_ context.Context, payload map[string]any, url string, _ *domainChatStorage.DeviceWebhookConfig) error {
		got <- deliveredWebhook{url: url, body: payload}
		return nil
	}
	return got
}

func recvWebhook(t *testing.T, got <-chan deliveredWebhook) deliveredWebhook {
	t.Helper()
	select {
	case delivered := <-got:
		return delivered
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for webhook submission")
		return deliveredWebhook{}
	}
}

func TestTemporaryBanPayload(t *testing.T) {
	now := time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		evt  events.TemporaryBan
		want map[string]any
	}{
		{
			name: "known reason with expiry",
			evt:  events.TemporaryBan{Code: events.TempBanSentToTooManyPeople, Expire: 2 * time.Hour},
			want: map[string]any{
				"code":               101,
				"reason":             "you sent too many messages to people who don't have you in their address books",
				"expires_in_seconds": int64(7200),
				"expires_at":         "2026-10-28T11:00:00Z",
			},
		},
		{
			name: "no expiry given",
			evt:  events.TemporaryBan{Code: events.TempBanBlockedByUsers},
			want: map[string]any{
				"code":               102,
				"reason":             "too many people blocked you",
				"expires_in_seconds": int64(0),
			},
		},
		{
			name: "unknown reason code",
			evt:  events.TemporaryBan{Code: 105, Expire: 90 * time.Second},
			want: map[string]any{
				"code":               105,
				"reason":             "you may have violated the terms of service (unknown error)",
				"expires_in_seconds": int64(90),
				"expires_at":         "2026-10-28T09:01:30Z",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, temporaryBanPayload(&tt.evt, now))
		})
	}
}

func TestReachoutTimelockPayload(t *testing.T) {
	active := &events.NotifyAccountReachoutTimelock{EnforcementType: "example-type", IsActive: true}
	active.TimeEnforcementEnds.Time = time.Date(2026, 10, 29, 6, 30, 0, 0, time.FixedZone("AST", 3*60*60))
	assert.Equal(t, map[string]any{
		"is_active":        true,
		"enforcement_type": "example-type",
		"ends_at":          "2026-10-29T03:30:00Z",
	}, reachoutTimelockPayload(active))

	lifted := &events.NotifyAccountReachoutTimelock{}
	assert.Equal(t, map[string]any{"is_active": false}, reachoutTimelockPayload(lifted))
}

func TestLoggedOutPayload(t *testing.T) {
	assert.Equal(t, map[string]any{
		"code":       406,
		"reason":     "logged out for unknown reason",
		"on_connect": true,
	}, loggedOutPayload(&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureUnknownLogout}))

	assert.Equal(t, map[string]any{
		"code":       401,
		"reason":     "logged out from another device",
		"on_connect": false,
	}, loggedOutPayload(&events.LoggedOut{Reason: events.ConnectFailureLoggedOut}))
}

func TestHandlerTemporaryBanBroadcastsAndForwards(t *testing.T) {
	got := captureDeviceWebhooks(t)
	inst := &DeviceInstance{id: "slot-ban", jid: "6281111111111@s.whatsapp.net", createdAt: time.Now()}

	go handler(context.Background(), inst, &events.TemporaryBan{Code: events.TempBanBlockedByUsers, Expire: time.Hour})

	msg := recvBroadcast(t)
	assert.Equal(t, "DEVICE_TEMPORARY_BAN", msg.Code)
	result, ok := msg.Result.(map[string]any)
	require.True(t, ok, "broadcast result = %#v", msg.Result)
	assert.Equal(t, "slot-ban", result["device_id"])
	assert.Equal(t, 102, result["code"])

	delivered := recvWebhook(t, got)
	assert.Equal(t, EventTypeDeviceTemporaryBan, delivered.body["event"])
	assert.Equal(t, "6281111111111@s.whatsapp.net", delivered.body["device_jid"])
	payload, ok := delivered.body["payload"].(map[string]any)
	require.True(t, ok, "webhook payload = %#v", delivered.body["payload"])
	assert.Equal(t, 102, payload["code"])
	assert.Equal(t, "too many people blocked you", payload["reason"])
	assert.Equal(t, int64(3600), payload["expires_in_seconds"])
}

func TestHandlerReachoutTimelockBroadcastsAndForwards(t *testing.T) {
	got := captureDeviceWebhooks(t)
	inst := &DeviceInstance{id: "slot-timelock", jid: "6283333333333@s.whatsapp.net", createdAt: time.Now()}
	evt := &events.NotifyAccountReachoutTimelock{EnforcementType: "example-type", IsActive: true}
	evt.TimeEnforcementEnds.Time = time.Date(2026, 10, 29, 3, 30, 0, 0, time.UTC)

	go handler(context.Background(), inst, evt)

	msg := recvBroadcast(t)
	assert.Equal(t, "DEVICE_REACHOUT_TIMELOCK", msg.Code)
	assert.Contains(t, msg.Message, "until 2026-10-29T03:30:00Z")

	delivered := recvWebhook(t, got)
	assert.Equal(t, EventTypeDeviceReachoutTimelock, delivered.body["event"])
	assert.Equal(t, "6283333333333@s.whatsapp.net", delivered.body["device_jid"])
	assert.Equal(t, map[string]any{
		"is_active":        true,
		"enforcement_type": "example-type",
		"ends_at":          "2026-10-29T03:30:00Z",
	}, delivered.body["payload"])
}

// The keep-slot reset that a remote logout triggers clears the device's JID, and the
// webhook config belongs to its stable slot ID. The logout webhook must still
// reach a device-only webhook, addressed to the JID the device had.
func TestHandlerLoggedOutForwardsWithIdentityFromBeforeReset(t *testing.T) {
	got := captureDeviceWebhooks(t)
	config.WhatsappWebhook = nil

	const jid = "6282222222222@s.whatsapp.net"
	deviceURL := "https://device.example.test/webhook"

	inst := &DeviceInstance{id: "slot-out", jid: jid, createdAt: time.Now()}
	// Stands in for the device manager's keep-slot callback.
	inst.SetChatStorage(deviceEventConfigRepo{records: []*domainChatStorage.DeviceRecord{{DeviceID: "slot-out", WebhookURL: &deviceURL}}})
	inst.SetOnLoggedOut(func(string) {
		inst.ResetClient()
	})

	go handler(context.Background(), inst, &events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureUnknownLogout})

	msg := recvBroadcast(t)
	assert.Equal(t, "DEVICE_LOGGED_OUT", msg.Code)
	assert.Equal(t, map[string]any{"device_id": "slot-out", "reason": "406: logged out for unknown reason"}, msg.Result)

	delivered := recvWebhook(t, got)
	assert.Equal(t, deviceURL, delivered.url)
	assert.Equal(t, EventTypeDeviceLoggedOut, delivered.body["event"])
	assert.Equal(t, jid, delivered.body["device_jid"])
	assert.Equal(t, "slot-out", delivered.body["device_id"])
	assert.Equal(t, map[string]any{
		"code":       406,
		"reason":     "logged out for unknown reason",
		"on_connect": true,
	}, delivered.body["payload"])

	assert.Empty(t, inst.JID(), "the keep-slot reset should still clear the JID")
}

// Two slots linked to one number share the bare JID. The record lookup rejects a shared
// JID as ambiguous, and a JID-to-session lookup can return the sibling, so a device event
// must be routed by the emitting slot ID and carry that slot's id.
func TestDeviceEventRoutesSharedNumberToEmittingSlot(t *testing.T) {
	got := captureDeviceWebhooks(t)
	config.WhatsappWebhook = nil

	const bareJID = "6284444444444@s.whatsapp.net"
	urlA, urlB := "https://slot-a.example.test/webhook", "https://slot-b.example.test/webhook"
	records := []*domainChatStorage.DeviceRecord{
		{DeviceID: "slot-a", JID: bareJID, ADJID: "6284444444444:5@s.whatsapp.net", WebhookURL: &urlA},
		{DeviceID: "slot-b", JID: bareJID, ADJID: "6284444444444:7@s.whatsapp.net", WebhookURL: &urlB},
	}

	slotB := &DeviceInstance{id: "slot-b", jid: bareJID, adJID: "6284444444444:7@s.whatsapp.net", createdAt: time.Now()}
	slotB.SetChatStorage(deviceEventConfigRepo{records: records})
	go handler(context.Background(), slotB, &events.TemporaryBan{Code: events.TempBanSentTooManySameMessage})
	recvBroadcast(t)

	delivered := recvWebhook(t, got)
	assert.Equal(t, urlB, delivered.url)
	assert.Equal(t, "slot-b", delivered.body["device_id"])
	assert.Equal(t, bareJID, delivered.body["device_jid"])
}

func TestDeviceEventWebhookDoesNotWaitForStalledWebsocket(t *testing.T) {
	got := captureDeviceWebhooks(t)
	inst := &DeviceInstance{id: "slot-stalled", jid: "6285555555555@s.whatsapp.net", createdAt: time.Now()}
	returned := make(chan struct{})
	// Nothing receives from websocket.Broadcast here, as with a stalled hub.
	go func() {
		handler(context.Background(), inst, &events.NotifyAccountReachoutTimelock{IsActive: true})
		close(returned)
	}()

	select {
	case delivered := <-got:
		assert.Equal(t, EventTypeDeviceReachoutTimelock, delivered.body["event"])
	case <-time.After(500 * time.Millisecond):
		t.Fatal("webhook waited for the websocket broadcast")
	}
	select {
	case <-returned:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not return while the websocket hub was stalled")
	}
}

// When the emitting slot's own record has no JID saved (auto-created slots are not
// persisted on connect), the shared bare JID can find only the sibling's record. That
// webhook is the sibling's, so the event must go to the global webhook instead.
func TestDeviceEventIgnoresSiblingRecordFoundByBareJID(t *testing.T) {
	got := captureDeviceWebhooks(t)

	const bareJID = "6286666666666@s.whatsapp.net"
	siblingURL := "https://slot-a.example.test/webhook"
	sibling := &domainChatStorage.DeviceRecord{DeviceID: "slot-a", JID: bareJID, ADJID: "6286666666666:5@s.whatsapp.net", WebhookURL: &siblingURL}

	slotB := &DeviceInstance{id: "slot-b", jid: bareJID, adJID: "6286666666666:7@s.whatsapp.net", createdAt: time.Now()}
	slotB.SetChatStorage(deviceEventConfigRepo{records: []*domainChatStorage.DeviceRecord{sibling}})
	go handler(context.Background(), slotB, &events.TemporaryBan{Code: events.TempBanBlockedByUsers})
	recvBroadcast(t)

	delivered := recvWebhook(t, got)
	assert.Equal(t, "https://global.example.test/webhook", delivered.url)
	assert.Equal(t, "slot-b", delivered.body["device_id"])
}

// deviceEventConfigRepo adapts the existing record fixtures to the slot storage API.
type deviceEventConfigRepo struct {
	domainChatStorage.IChatStorageRepository
	records []*domainChatStorage.DeviceRecord
}

func (r deviceEventConfigRepo) GetDeviceWebhookConfig(_ context.Context, id string) (*domainChatStorage.DeviceWebhookConfig, error) {
	for _, rec := range r.records {
		if rec.DeviceID == id {
			return webhookConfigFromRecord(rec), nil
		}
	}
	return nil, nil
}

func TestConnectionPayloads(t *testing.T) {
	paired := pairedPayload(&events.PairSuccess{
		ID:       types.NewADJID("6281234567890", 0, 12),
		LID:      types.NewJID("123456789012345", types.HiddenUserServer),
		Platform: "android",
	})
	assert.Equal(t, map[string]any{
		"jid":      "6281234567890@s.whatsapp.net",
		"lid":      "123456789012345@lid",
		"platform": "android",
	}, paired)

	assert.Equal(t, map[string]any{"reason": "connection_lost", "auto_reconnect": true},
		disconnectedPayload(disconnectConnectionLost, true))
	assert.Equal(t, map[string]any{"reason": "connect_failure", "auto_reconnect": false, "code": 418, "message": "teapot"},
		connectFailurePayload(&events.ConnectFailure{Reason: 418, Message: "teapot"}))
}

func TestHandlerConnectionEventsForward(t *testing.T) {
	tests := []struct {
		name string
		evt  any
		want map[string]any
	}{
		{"connection lost", &events.Disconnected{}, map[string]any{"reason": "connection_lost", "auto_reconnect": true}},
		{"connection lost before pairing", &events.Disconnected{}, map[string]any{"reason": "connection_lost", "auto_reconnect": false}},
		{"client outdated", &events.ClientOutdated{}, map[string]any{"reason": "client_outdated", "auto_reconnect": false}},
		{"connect failure", &events.ConnectFailure{Reason: 418}, map[string]any{"reason": "connect_failure", "auto_reconnect": false, "code": 418}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := captureDeviceWebhooks(t)
			inst := &DeviceInstance{id: "slot-conn", jid: "6282222222222@s.whatsapp.net", createdAt: time.Now()}
			if tt.want["auto_reconnect"] == true {
				// whatsmeow retries only a paired client with auto-reconnect on.
				jid := types.NewJID("6282222222222", types.DefaultUserServer)
				inst.client = &whatsmeow.Client{EnableAutoReconnect: true, Store: &store.Device{ID: &jid}}
			}

			go handler(context.Background(), inst, tt.evt)

			delivered := recvWebhook(t, got)
			assert.Equal(t, EventTypeDeviceDisconnected, delivered.body["event"])
			assert.Equal(t, "slot-conn", delivered.body["device_id"])
			assert.Equal(t, tt.want, delivered.body["payload"])
		})
	}
}

func TestHandlerStreamReplacedForwardsDisconnect(t *testing.T) {
	got := captureDeviceWebhooks(t)
	inst := &DeviceInstance{id: "slot-replaced", jid: "6284444444444@s.whatsapp.net", createdAt: time.Now()}

	go handler(context.Background(), inst, &events.StreamReplaced{})

	assert.Equal(t, "DEVICE_STREAM_REPLACED", recvBroadcast(t).Code)
	delivered := recvWebhook(t, got)
	assert.Equal(t, EventTypeDeviceDisconnected, delivered.body["event"])
	assert.Equal(t, map[string]any{"reason": "stream_replaced", "auto_reconnect": false}, delivered.body["payload"])
}

func (deviceEventConfigRepo) QueueBlastPause(string, string) {}

func TestQRPayload(t *testing.T) {
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	code := whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "2@ref,key", Timeout: time.Minute}
	assert.Equal(t, map[string]any{
		"status":          "code",
		"sequence":        1,
		"code":            "2@ref,key",
		"timeout_seconds": int64(60),
		"expires_at":      "2026-12-18T09:01:00Z",
	}, qrPayload(code, 1, now))
	assert.Equal(t, map[string]any{"status": "timeout", "sequence": 6}, qrPayload(whatsmeow.QRChannelTimeout, 6, now))
	assert.Equal(t, map[string]any{"status": "err-unexpected-state", "sequence": 0}, qrPayload(whatsmeow.QRChannelErrUnexpectedEvent, 0, now))
}

// A live QR code lets whoever scans it link their own account to the slot, so
// device.qr reaches a webhook only when its event list names it.
func TestDeviceQRIsOptInForWebhooks(t *testing.T) {
	original := config.WhatsappWebhookEvents
	t.Cleanup(func() { config.WhatsappWebhookEvents = original })
	listed, other := "message, DEVICE.QR", "message"

	config.WhatsappWebhookEvents = nil
	assert.True(t, isEventWhitelistedForDevice(EventTypeDeviceConnected, nil), "an empty list still allows other events")
	assert.False(t, isEventWhitelistedForDevice(EventTypeDeviceQR, nil))
	assert.False(t, isEventWhitelistedForDevice(EventTypeDeviceQR, &domainChatStorage.DeviceWebhookConfig{}), "inherits the empty global list")
	assert.False(t, isEventWhitelistedForDevice(EventTypeDeviceQR, &domainChatStorage.DeviceWebhookConfig{WebhookEvents: other}))
	assert.True(t, isEventWhitelistedForDevice(EventTypeDeviceQR, &domainChatStorage.DeviceWebhookConfig{WebhookEvents: listed}))

	config.WhatsappWebhookEvents = []string{"device.qr"}
	assert.True(t, isEventWhitelistedForDevice(EventTypeDeviceQR, nil))
	assert.True(t, isEventWhitelistedForDevice(EventTypeDeviceQR, &domainChatStorage.DeviceWebhookConfig{}))
	assert.False(t, isEventWhitelistedForDevice(EventTypeDeviceQR, &domainChatStorage.DeviceWebhookConfig{WebhookEvents: other}), "a device list replaces the global one")
}

// Without any webhook URL a device event used to be dropped before its body
// left the handler; a subscribed /ws socket of the slot must still get it.
func TestLoginQRReachesSubscribedWebsocketWithoutWebhook(t *testing.T) {
	got := captureDeviceWebhooks(t)
	config.WhatsappWebhook = nil
	original := wsSubscribedFn
	t.Cleanup(func() { wsSubscribedFn = original })
	wsSubscribedFn = func(slot, event string) bool { return slot == "slot-qr" && event == EventTypeDeviceQR }

	inst := &DeviceInstance{id: "slot-qr", createdAt: time.Now()}
	item := whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "2@second", Timeout: 20 * time.Second}
	go ForwardLoginQR(context.Background(), inst, item, 2)

	msg := recvBroadcast(t)
	assert.Equal(t, "slot-qr", msg.DeviceID)
	assert.Equal(t, EventTypeDeviceQR, msg.Event)
	assert.Equal(t, "WEBHOOK_EVENT", msg.Code)
	assert.Equal(t, EventTypeDeviceQR, msg.Message)
	raw, ok := msg.Result.(json.RawMessage)
	require.True(t, ok, "result = %#v", msg.Result)
	var body struct {
		Event    string         `json:"event"`
		DeviceID string         `json:"device_id"`
		Payload  map[string]any `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	assert.Equal(t, EventTypeDeviceQR, body.Event)
	assert.Equal(t, "slot-qr", body.DeviceID)
	assert.Equal(t, "2@second", body.Payload["code"])
	assert.Equal(t, float64(2), body.Payload["sequence"])
	select {
	case delivered := <-got:
		t.Fatalf("no webhook is configured, got %v", delivered.body)
	default:
	}

	// A webhook that lists device.qr receives the same event through the device policy.
	config.WhatsappWebhook = []string{"https://global.example.test/webhook"}
	config.WhatsappWebhookEvents = []string{EventTypeDeviceQR}
	wsSubscribedFn = original
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		ForwardLoginQR(context.Background(), inst, whatsmeow.QRChannelTimeout, 6)
	}()
	delivered := recvWebhook(t, got)
	<-returned
	assert.Equal(t, EventTypeDeviceQR, delivered.body["event"])
	assert.Equal(t, map[string]any{"status": "timeout", "sequence": 6}, delivered.body["payload"])
}

type delayedQRConfig struct {
	domainChatStorage.IChatStorageRepository
	resume chan struct{}
}

func (r delayedQRConfig) GetDeviceWebhookConfig(context.Context, string) (*domainChatStorage.DeviceWebhookConfig, error) {
	<-r.resume
	return nil, nil
}

func TestLoginQRReplacementDuringWebhookLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := captureDeviceWebhooks(t)
		config.WhatsappWebhookEvents = []string{EventTypeDeviceQR}
		subscribed, broadcast := wsSubscribedFn, websocket.Broadcast
		t.Cleanup(func() { wsSubscribedFn, websocket.Broadcast = subscribed, broadcast })
		wsSubscribedFn = func(_, event string) bool { return event == EventTypeDeviceQR }
		websocket.Broadcast = make(chan websocket.BroadcastMessage, 4)

		repo := delayedQRConfig{resume: make(chan struct{})}
		old := &whatsmeow.Client{}
		slot := NewDeviceInstance("sales", old, repo)
		oldCtx, cancel := context.WithCancel(t.Context())
		require.True(t, slot.TrackLoginQR(old, cancel))
		code := whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "old"}
		go ForwardLoginQR(oldCtx, slot, code, 1)
		synctest.Wait() // The old code is waiting for the webhook policy.

		next := &whatsmeow.Client{}
		slot.SetClient(next)
		require.ErrorIs(t, oldCtx.Err(), context.Canceled)
		slot.SetChatStorage(nil)
		current, cancelNext := context.WithCancel(t.Context())
		require.True(t, slot.TrackLoginQR(next, cancelNext))
		require.False(t, slot.TrackLoginQR(old, cancel))
		ForwardLoginQR(current, slot, whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "new"}, 1)
		synctest.Wait()
		close(repo.resume)
		ForwardLoginQR(oldCtx, slot, whatsmeow.QRChannelTimeout, 1)
		synctest.Wait()

		assert.Len(t, got, 1)
		assert.Len(t, websocket.Broadcast, 1)
		require.Equal(t, "new", recvWebhook(t, got).body["payload"].(map[string]any)["code"])
		require.Contains(t, string(recvBroadcast(t).Result.(json.RawMessage)), `"code":"new"`)
	})
}

func TestLoginQRResetCancelsWebhookDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		captureDeviceWebhooks(t)
		config.WhatsappWebhookEvents = []string{EventTypeDeviceQR}
		client := &whatsmeow.Client{}
		slot := NewDeviceInstance("sales", client, nil)
		login, cancel := context.WithCancel(t.Context())
		require.True(t, slot.TrackLoginQR(client, cancel))
		started := make(chan context.Context, 1)
		submitWebhookFn = func(ctx context.Context, _ map[string]any, _ string, _ *domainChatStorage.DeviceWebhookConfig) error {
			started <- ctx
			<-ctx.Done()
			return nil
		}
		ForwardLoginQR(login, slot, whatsmeow.QRChannelTimeout, 1)
		synctest.Wait()
		require.Len(t, started, 1)
		delivery := <-started
		require.NoError(t, delivery.Err())
		slot.ResetClient()
		require.ErrorIs(t, delivery.Err(), context.Canceled)
	})
}
