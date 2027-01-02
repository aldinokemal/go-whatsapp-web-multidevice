package whatsapp

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// The webhook body is compared as JSON, the form receivers parse. The key only
// leaves GOWA when raw messages are enabled.
func TestHandleScheduledMessage(t *testing.T) {
	quietLog(t)
	delivered := captureDeviceWebhooks(t)
	originalRaw := config.WhatsappWebhookIncludeRaw
	t.Cleanup(func() { config.WhatsappWebhookIncludeRaw = originalRaw })

	ownJID := types.NewADJID("5511999999999", 0, 3)
	slot := NewDeviceInstance("slot", &whatsmeow.Client{Store: &store.Device{ID: &ownJID}}, nil)
	mex := events.MexNotificationData{Timestamp: time.Date(2026, 11, 30, 21, 40, 13, 0, time.UTC)}
	reveal := &events.ScheduledMessageReveal{
		Mex:                mex,
		ChatJID:            types.NewJID("223754944819424", types.HiddenUserServer),
		SenderJID:          types.NewJID("223754944819424", types.HiddenUserServer),
		RevealKeyID:        "RKID1",
		RevealKey:          bytes.Repeat([]byte{1}, 32),
		ScheduledTimestamp: jsontime.U(time.Date(2026, 11, 30, 21, 40, 0, 0, time.UTC)),
	}
	post := &events.ScheduledMessagePost{Mex: mex, ChatJID: types.NewJID("120363424051089958", types.GroupServer), RevealKeyID: "RKID2", Status: "SUCCESS"}

	tests := []struct {
		name string
		evt  any
		raw  bool
		want string
	}{
		{
			name: "reveal", evt: reveal,
			want: `{"action":"reveal","chat_id":"223754944819424@lid","chat_lid":"223754944819424@lid","from":"223754944819424@lid","from_lid":"223754944819424@lid","reveal_key_id":"RKID1","scheduled_at":"2026-11-30T21:40:00Z"}`,
		},
		{
			name: "reveal with raw", evt: reveal, raw: true,
			want: `{"action":"reveal","chat_id":"223754944819424@lid","chat_lid":"223754944819424@lid","from":"223754944819424@lid","from_lid":"223754944819424@lid","raw":{"chat_jid":"223754944819424@lid","sender_user_jid":"223754944819424@lid","rkid":"RKID1","rk":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=","st":1796074800},"reveal_key_id":"RKID1","scheduled_at":"2026-11-30T21:40:00Z"}`,
		},
		{
			name: "post", evt: post,
			want: `{"action":"post","chat_id":"120363424051089958@g.us","reveal_key_id":"RKID2","status":"SUCCESS"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config.WhatsappWebhookIncludeRaw = tt.raw

			handler(t.Context(), slot, tt.evt)
			incomingMessageTasks.Wait()

			body := recvWebhook(t, delivered).body
			if body["event"] != "message.scheduled" || body["timestamp"] != "2026-11-30T21:40:13Z" || body["device_jid"] != "5511999999999@s.whatsapp.net" {
				t.Fatalf("unexpected envelope: %#v", body)
			}
			got, err := json.Marshal(body["payload"])
			if err != nil {
				t.Fatal(err)
			}
			var actual, expected map[string]any
			if err := json.Unmarshal(got, &actual); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tt.want), &expected); err != nil {
				t.Fatal(err)
			}
			assertPayloadEqual(t, actual, expected)
		})
	}
}
