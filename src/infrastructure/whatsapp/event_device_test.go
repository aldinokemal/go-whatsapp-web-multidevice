package whatsapp

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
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
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	code := whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "2@ref,key", Timeout: time.Minute}
	assert.Equal(t, map[string]any{
		"status": "code", "sequence": int64(1), "qr_code": "2@ref,key", "expires_in_seconds": int64(60), "expires_at": "2026-12-25T09:01:00Z",
	}, qrPayload(code, 1, now))
	assert.Equal(t, map[string]any{"status": "timeout", "sequence": int64(6)}, qrPayload(whatsmeow.QRChannelTimeout, 6, now))
}

// Whoever scans a live QR code links their account to the slot, so a webhook
// receives device.qr only when its event list names it.
func TestDeviceQRIsOptInForWebhooks(t *testing.T) {
	got := captureDeviceWebhooks(t)
	inst := &DeviceInstance{id: "slot-qr", createdAt: time.Now()}
	device := func(events string) *domainChatStorage.DeviceWebhookConfig {
		return &domainChatStorage.DeviceWebhookConfig{WebhookEvents: events}
	}

	assert.True(t, isEventWhitelistedForDevice(EventTypeDeviceConnected, nil), "an empty list still allows other events")
	assert.False(t, isEventWhitelistedForDevice(EventTypeDeviceQR, nil))
	assert.False(t, isEventWhitelistedForDevice(EventTypeDeviceQR, device("")), "inherits the empty global list")
	assert.True(t, isEventWhitelistedForDevice(EventTypeDeviceQR, device("message, DEVICE.QR")))

	config.WhatsappWebhookEvents = []string{"device.qr"}
	assert.True(t, isEventWhitelistedForDevice(EventTypeDeviceQR, device("")))
	assert.False(t, isEventWhitelistedForDevice(EventTypeDeviceQR, device("message")), "a device list replaces the global one")
	ForwardLoginQR(t.Context(), inst, nil, whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "2@second", Timeout: 20 * time.Second})
	body := recvWebhook(t, got).body
	assert.Equal(t, EventTypeDeviceQR, body["event"])
	assert.Equal(t, "slot-qr", body["device_id"])
	assert.Equal(t, "2@second", body["payload"].(map[string]any)["qr_code"])
}

type slowWebhookConfigRepo struct{ deviceEventConfigRepo }

func (slowWebhookConfigRepo) GetDeviceWebhookConfig(context.Context, string) (*domainChatStorage.DeviceWebhookConfig, error) {
	time.Sleep(500 * time.Millisecond)
	return nil, nil
}

// whatsmeow leaves items in the QR channel after Disconnect. Reported once the
// next login owns the slot, an old code or state would look current.
func TestDeviceQRDropsReplacedLogin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := captureDeviceWebhooks(t)
		config.WhatsappWebhookEvents = []string{EventTypeDeviceQR}
		client := func() *whatsmeow.Client { return &whatsmeow.Client{Store: &store.Device{}} }
		code := func(text string) whatsmeow.QRChannelItem {
			return whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: text, Timeout: time.Minute}
		}
		replaced, current := client(), client()
		slot := NewDeviceInstance("slot-qr", nil, slowWebhookConfigRepo{})
		slot.jid = "628123456789@s.whatsapp.net" // the previous account, kept only as a cleanup hint
		slot.SetClient(replaced)

		start := time.Now()
		ForwardLoginQR(t.Context(), slot, replaced, code("first"))
		assert.Zero(t, time.Since(start), "waiting for the webhook lookup would age the next code")
		first := recvWebhook(t, got).body
		assert.NotContains(t, first, "device_jid", "the slot is not paired")

		ForwardLoginQR(t.Context(), slot, replaced, code("replaced during the webhook lookup"))
		synctest.Wait() // the lookup has started
		slot.SetClient(current)
		ForwardLoginQR(t.Context(), slot, replaced, whatsmeow.QRChannelTimeout)
		ForwardLoginQR(t.Context(), slot, current, code("second"))
		second := recvWebhook(t, got).body
		assert.Equal(t, "second", second["payload"].(map[string]any)["qr_code"])
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Empty(t, got, "the replaced login reports nothing")

		ForwardLoginQR(t.Context(), slot, current, code("paired during the webhook lookup"))
		synctest.Wait()
		account := types.NewADJID("6281234567890", 0, 12)
		current.Store.ID = &account
		slot.snapshotForEvent(current, &events.PairSuccess{ID: account})
		ForwardLoginQR(t.Context(), slot, current, code("queued before the pairing"))
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Empty(t, got, "a paired slot has no code to show")

		sequence := func(body map[string]any) int64 { return body["payload"].(map[string]any)["sequence"].(int64) }
		assert.Greater(t, sequence(second), sequence(first), "orders events across logins")
		assert.Greater(t, sequence(first), int64(1_700_000_000_000), "starts from the clock, so a restart never lowers it")
	})
}
