package whatsapp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestCreateCallStatePayload(t *testing.T) {
	quietLog(t)
	caller := types.NewJID("6289685000000", types.DefaultUserServer)
	me := types.NewADJID("6281234567890", 0, 3)
	meta := types.BasicCallMeta{
		From:        me,
		Timestamp:   time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC),
		CallCreator: caller,
		CallID:      "CALL1",
	}

	body := createCallStatePayload(context.Background(), EventTypeCallAccept, meta, "6281234567890@s.whatsapp.net", nil)

	assert.Equal(t, "call.accept", body["event"])
	assert.Equal(t, "2026-12-10T08:00:00Z", body["timestamp"])
	assert.Equal(t, "6281234567890@s.whatsapp.net", body["device_jid"])
	assert.Equal(t, map[string]any{
		"call_id":   "CALL1",
		"from":      "6289685000000@s.whatsapp.net",
		"by":        "6281234567890@s.whatsapp.net",
		"by_device": uint16(3),
	}, body["payload"])
}

func TestHandlerCallStateEventsForward(t *testing.T) {
	quietLog(t)
	meta := types.BasicCallMeta{
		CallCreator: types.NewJID("123456789012345", types.HiddenUserServer),
		CallID:      "CALL2",
		GroupJID:    types.NewJID("120363402106000000", types.GroupServer),
	}
	tests := []struct {
		evt   any
		event string
		extra map[string]any
	}{
		{&events.CallAccept{BasicCallMeta: meta, CallRemoteMeta: types.CallRemoteMeta{RemotePlatform: "iphone"}}, "call.accept", map[string]any{"remote_platform": "iphone"}},
		{&events.CallReject{BasicCallMeta: meta}, "call.reject", map[string]any{}},
		{&events.CallReject{BasicCallMeta: meta, Data: &waBinary.Node{Tag: "reject"}}, "call.reject", map[string]any{}},
		{&events.CallReject{BasicCallMeta: meta, Data: &waBinary.Node{Tag: "reject", Attrs: waBinary.Attrs{"reason": "busy"}}}, "call.reject", map[string]any{"reason": "busy"}},
		{&events.CallTerminate{BasicCallMeta: meta, Reason: "timeout"}, "call.terminate", map[string]any{"reason": "timeout"}},
	}
	for _, tt := range tests {
		t.Run(tt.event, func(t *testing.T) {
			got := captureDeviceWebhooks(t)
			inst := &DeviceInstance{id: "slot-call", jid: "6285555555555@s.whatsapp.net", createdAt: time.Now()}

			go handler(context.Background(), inst, tt.evt)

			delivered := recvWebhook(t, got)
			assert.Equal(t, tt.event, delivered.body["event"])
			want := map[string]any{
				"call_id":   "CALL2",
				"from_lid":  "123456789012345@lid",
				"from":      "123456789012345@lid",
				"group_jid": "120363402106000000@g.us",
			}
			for key, value := range tt.extra {
				want[key] = value
			}
			assert.Equal(t, want, delivered.body["payload"])
		})
	}
}

// An offer for a call that is already over still reaches the webhook and the call
// log, but GOWA must not send WhatsApp a reject for it.
func TestHandleCallOfferAlreadyEnded(t *testing.T) {
	quietLog(t)
	autoReject := config.WhatsappAutoRejectCall
	config.WhatsappAutoRejectCall = true
	t.Cleanup(func() { config.WhatsappAutoRejectCall = autoReject })
	peer := types.NewJID("6289685000000", types.DefaultUserServer)
	account := types.NewADJID("6281234567890", 0, 3)
	tests := []struct {
		name  string
		offer waBinary.Node
		extra map[string]any
		live  bool
	}{
		{name: "live", live: true},
		{name: "not ended", offer: waBinary.Node{Attrs: waBinary.Attrs{"is_call_ended": "0"}}, live: true},
		{name: "ended", offer: waBinary.Node{Attrs: waBinary.Attrs{"is_call_ended": "1"}},
			extra: map[string]any{"is_call_ended": true}},
		{name: "reason only", offer: waBinary.Node{Attrs: waBinary.Attrs{"terminate_reason": "accepted_elsewhere"}},
			extra: map[string]any{"is_call_ended": true, "terminate_reason": "accepted_elsewhere"}},
		{name: "reason in hint", offer: waBinary.Node{
			Attrs:   waBinary.Attrs{"is_call_ended": "1"},
			Content: []waBinary.Node{{Tag: "terminate_hint", Attrs: waBinary.Attrs{"terminate_reason": "timeout"}}},
		}, extra: map[string]any{"is_call_ended": true, "terminate_reason": "timeout"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := captureDeviceWebhooks(t)
			repo := eventTestStore(t)
			client := &whatsmeow.Client{Store: &store.Device{ID: &account}}
			ctx := ContextWithDevice(t.Context(), NewDeviceInstance("slot-call", client, repo))
			hooks := logrus.StandardLogger().ReplaceHooks(make(logrus.LevelHooks))
			t.Cleanup(func() { logrus.StandardLogger().ReplaceHooks(hooks) })
			hook := logrustest.NewLocal(logrus.StandardLogger())
			tt.offer.Tag = "offer"

			// A nil client fails the reject at once, which leaves the attempt in the log.
			handleCallOffer(ctx, &events.CallOffer{
				BasicCallMeta: types.BasicCallMeta{From: peer, CallCreator: peer, CallID: "CALL3", Timestamp: time.Now()},
				Data:          &tt.offer,
			}, repo, "", nil)

			rejected := false
			for _, entry := range hook.AllEntries() {
				rejected = rejected || strings.HasPrefix(entry.Message, "Failed to reject call")
			}
			assert.Equal(t, tt.live, rejected)
			want := map[string]any{
				"call_id":       "CALL3",
				"from":          "6289685000000@s.whatsapp.net",
				"auto_rejected": false,
			}
			for key, value := range tt.extra {
				want[key] = value
			}
			payload := recvWebhook(t, got).body["payload"].(map[string]any)
			delete(payload, "sender_display_name")
			assert.Equal(t, want, payload)
			stored, err := repo.GetMessageByIDChatAndDevice(account.ToNonAD().String(), peer.String(), "call:CALL3")
			assert.NoError(t, err)
			if assert.NotNil(t, stored) {
				assert.JSONEq(t, `{"call_id":"CALL3","auto_rejected":false}`, stored.CallMetadata)
			}
		})
	}
}
