package whatsapp

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// WhatsApp keeps view-once content on the phone. Webhooks learn that the message
// arrived; every other undecryptable message stays log-only.
func TestHandleUndecryptableMessage_ViewOnceNotice(t *testing.T) {
	quietLog(t)
	delivered := captureDeviceWebhooks(t)
	originalRaw, originalOutput := config.WhatsappWebhookIncludeRaw, logrus.StandardLogger().Out
	t.Cleanup(func() {
		config.WhatsappWebhookIncludeRaw = originalRaw
		logrus.SetOutput(originalOutput)
	})

	ownJID := types.NewADJID("5511999999999", 0, 3)
	slot := NewDeviceInstance("slot", &whatsmeow.Client{Store: &store.Device{ID: &ownJID}}, nil)
	contact := types.NewJID("5511988887777", types.DefaultUserServer)
	group := types.NewJID("120363424051089958", types.GroupServer)
	at := time.Date(2026, 11, 30, 21, 40, 12, 0, time.UTC)

	received := func(chat, sender types.JID) types.MessageInfo {
		return types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: chat.Server == types.GroupServer},
			ID:            "VIEWONCE1", PushName: "John", Timestamp: at,
		}
	}
	sentFromPhone := received(contact, ownJID)
	sentFromPhone.IsFromMe = true

	viewOnce := events.UnavailableTypeViewOnce
	tests := []struct {
		name    string
		info    types.MessageInfo
		kind    events.UnavailableType
		raw     bool
		payload map[string]any // nil: nothing is sent
	}{
		{
			name: "received", info: received(contact, contact), kind: viewOnce,
			payload: map[string]any{"chat_id": "5511988887777@s.whatsapp.net", "from": "5511988887777@s.whatsapp.net", "is_from_me": false},
		},
		{
			name: "sent from the phone", info: sentFromPhone, kind: viewOnce,
			payload: map[string]any{"chat_id": "5511988887777@s.whatsapp.net", "from": "5511999999999@s.whatsapp.net", "is_from_me": true},
		},
		{
			name: "group with raw", info: received(group, contact), kind: viewOnce, raw: true,
			payload: map[string]any{"chat_id": "120363424051089958@g.us", "from": "5511988887777@s.whatsapp.net", "is_from_me": false},
		},
		{name: "status", info: received(types.StatusBroadcastJID, contact), kind: viewOnce},
		{name: "retried by whatsmeow", info: received(contact, contact), kind: events.UnavailableTypeUnknown},
		{name: "dropped by the sender", info: received(contact, contact), kind: events.UnavailableTypeSenderDrop},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config.WhatsappWebhookIncludeRaw = tt.raw
			var logs bytes.Buffer
			logrus.SetOutput(&logs)

			handler(t.Context(), slot, &events.UndecryptableMessage{Info: tt.info, IsUnavailable: true, UnavailableType: tt.kind})
			incomingMessageTasks.Wait()

			if tt.payload == nil {
				if len(delivered) != 0 {
					t.Fatalf("unexpected webhook: %#v", (<-delivered).body)
				}
				return
			}
			body := recvWebhook(t, delivered).body
			if body["event"] != "message" || body["device_jid"] != "5511999999999@s.whatsapp.net" {
				t.Fatalf("unexpected envelope: %#v", body)
			}
			payload := body["payload"].(map[string]any)
			for key, want := range tt.payload {
				if payload[key] != want {
					t.Errorf("payload[%q] = %#v, want %#v", key, payload[key], want)
				}
			}
			for key, want := range map[string]any{"id": "VIEWONCE1", "timestamp": "2026-11-30T21:40:12Z", "view_once": true, "unavailable": true} {
				if payload[key] != want {
					t.Errorf("payload[%q] = %#v, want %#v", key, payload[key], want)
				}
			}
			if raw, ok := payload["raw"].(map[string]any); ok != tt.raw {
				t.Errorf("raw = %#v, want present: %v", payload["raw"], tt.raw)
			} else if ok && !reflect.DeepEqual(raw["message"], json.RawMessage("{}")) {
				t.Errorf("raw message = %s, want {}", raw["message"])
			}
			if strings.Contains(logs.String(), "Unrecognized message type") {
				t.Errorf("an expected notice was logged as unrecognized: %s", logs.String())
			}
		})
	}
}
