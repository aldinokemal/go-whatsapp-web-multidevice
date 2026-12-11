package whatsapp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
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
		"call_id": "CALL1",
		"from":    "6289685000000@s.whatsapp.net",
		"by":      "6281234567890@s.whatsapp.net",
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
