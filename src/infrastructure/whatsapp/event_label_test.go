package whatsapp

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func TestBuildLabelAppStatePayload(t *testing.T) {
	tests := []struct {
		name      string
		evt       *events.AppState
		eventName string
		payload   map[string]any
	}{
		{
			name: "label edit",
			evt: &events.AppState{
				Index: []string{"label_edit", "9"},
				SyncActionValue: &waSyncAction.SyncActionValue{
					LabelEditAction: &waSyncAction.LabelEditAction{
						Name:        proto.String("Accounts"),
						Color:       proto.Int32(8),
						Deleted:     proto.Bool(false),
						OrderIndex:  proto.Int32(9),
						IsActive:    proto.Bool(true),
						IsImmutable: proto.Bool(false),
						Type:        waSyncAction.LabelEditAction_CUSTOM.Enum(),
					},
				},
			},
			eventName: EventTypeLabelEdit,
			payload: map[string]any{
				"label_id":     "9",
				"name":         "Accounts",
				"color":        int32(8),
				"deleted":      false,
				"order_index":  int32(9),
				"is_active":    true,
				"is_immutable": false,
				"type":         "CUSTOM",
			},
		},
		{
			name: "label association",
			evt: &events.AppState{
				Index: []string{"label_jid", "9", "120363424051089958@g.us"},
				SyncActionValue: &waSyncAction.SyncActionValue{
					LabelAssociationAction: &waSyncAction.LabelAssociationAction{
						Labeled: proto.Bool(true),
					},
				},
			},
			eventName: EventTypeLabelAssociation,
			payload: map[string]any{
				"label_id": "9",
				"labeled":  true,
				"chat_id":  "120363424051089958@g.us",
			},
		},
		{
			name: "label association with lid",
			evt: &events.AppState{
				Index: []string{"label_jid", "9", "223754944819424@lid"},
				SyncActionValue: &waSyncAction.SyncActionValue{
					LabelAssociationAction: &waSyncAction.LabelAssociationAction{
						Labeled: proto.Bool(false),
					},
				},
			},
			eventName: EventTypeLabelAssociation,
			payload: map[string]any{
				"label_id": "9",
				"labeled":  false,
				"chat_id":  "223754944819424@lid",
				"chat_lid": "223754944819424@lid",
			},
		},
		{
			name: "label association with unparsable chat id",
			evt: &events.AppState{
				Index: []string{"label_jid", "9", "invalid-chat-id"},
				SyncActionValue: &waSyncAction.SyncActionValue{
					LabelAssociationAction: &waSyncAction.LabelAssociationAction{
						Labeled: proto.Bool(true),
					},
				},
			},
			eventName: EventTypeLabelAssociation,
			payload: map[string]any{
				"label_id": "9",
				"labeled":  true,
				"chat_id":  "invalid-chat-id",
			},
		},
		{
			name: "unrelated appstate",
			evt: &events.AppState{
				Index: []string{"mute", "120363424051089958@g.us"},
				SyncActionValue: &waSyncAction.SyncActionValue{
					LabelAssociationAction: &waSyncAction.LabelAssociationAction{
						Labeled: proto.Bool(true),
					},
				},
			},
		},
		// Defensive guard cases
		{
			name: "nil evt",
			evt:  nil,
		},
		{
			name: "nil SyncActionValue",
			evt: &events.AppState{
				Index:           []string{"label_edit", "9"},
				SyncActionValue: nil,
			},
		},
		{
			name: "label edit with short index",
			evt: &events.AppState{
				Index: []string{"label_edit"},
				SyncActionValue: &waSyncAction.SyncActionValue{
					LabelEditAction: &waSyncAction.LabelEditAction{
						Name: proto.String("Test"),
					},
				},
			},
		},
		{
			name: "label edit with nil LabelEditAction",
			evt: &events.AppState{
				Index: []string{"label_edit", "9"},
				SyncActionValue: &waSyncAction.SyncActionValue{
					LabelEditAction: nil,
				},
			},
		},
		{
			name: "label association with short index",
			evt: &events.AppState{
				Index: []string{"label_jid", "9"},
				SyncActionValue: &waSyncAction.SyncActionValue{
					LabelAssociationAction: &waSyncAction.LabelAssociationAction{
						Labeled: proto.Bool(true),
					},
				},
			},
		},
		{
			name: "label association with nil LabelAssociationAction",
			evt: &events.AppState{
				Index: []string{"label_jid", "9", "120363424051089958@g.us"},
				SyncActionValue: &waSyncAction.SyncActionValue{
					LabelAssociationAction: nil,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eventName, payload := buildLabelAppStatePayload(context.Background(), tt.evt, nil)
			if eventName != tt.eventName {
				t.Fatalf("expected event %q, got %q", tt.eventName, eventName)
			}
			assertPayloadEqual(t, payload, tt.payload)
		})
	}
}

func TestIsLabelAppState(t *testing.T) {
	if !isLabelAppState(&events.AppState{Index: []string{"label_edit", "9"}}) {
		t.Fatal("expected label_edit to be recognized")
	}
	if !isLabelAppState(&events.AppState{Index: []string{"label_jid", "9", "120363424051089958@g.us"}}) {
		t.Fatal("expected label_jid to be recognized")
	}
	if isLabelAppState(&events.AppState{Index: []string{"mute", "120363424051089958@g.us"}}) {
		t.Fatal("expected unrelated appstate to be ignored")
	}
}

func TestLabelAppStateTimestamp(t *testing.T) {
	t.Run("nil evt falls back to now", func(t *testing.T) {
		before := time.Now().UTC().Truncate(time.Second)
		result := labelAppStateTimestamp(&events.AppState{})
		parsed, err := time.Parse(time.RFC3339, result)
		if err != nil {
			t.Fatalf("expected RFC3339 timestamp, got %q: %v", result, err)
		}
		if parsed.Before(before) {
			t.Fatalf("expected fallback timestamp to be >= %v, got %v", before, parsed)
		}
	})

	t.Run("zero timestamp falls back to now", func(t *testing.T) {
		before := time.Now().UTC().Truncate(time.Second)
		result := labelAppStateTimestamp(&events.AppState{
			SyncActionValue: &waSyncAction.SyncActionValue{
				Timestamp: proto.Int64(0),
			},
		})
		parsed, err := time.Parse(time.RFC3339, result)
		if err != nil {
			t.Fatalf("expected RFC3339 timestamp, got %q: %v", result, err)
		}
		if parsed.Before(before) {
			t.Fatalf("expected fallback timestamp to be >= %v, got %v", before, parsed)
		}
	})

	t.Run("valid ms timestamp is formatted correctly", func(t *testing.T) {
		// 2024-01-15T10:30:00Z in milliseconds
		ms := int64(1705314600000)
		expected := "2024-01-15T10:30:00Z"
		result := labelAppStateTimestamp(&events.AppState{
			SyncActionValue: &waSyncAction.SyncActionValue{
				Timestamp: proto.Int64(ms),
			},
		})
		if result != expected {
			t.Fatalf("expected %q, got %q", expected, result)
		}
	})
}

func assertPayloadEqual(t *testing.T, actual map[string]any, expected map[string]any) {
	t.Helper()

	if len(actual) != len(expected) {
		t.Fatalf("expected payload length %d, got %d: %#v", len(expected), len(actual), actual)
	}
	for key, expectedValue := range expected {
		actualValue, ok := actual[key]
		if !ok {
			t.Fatalf("expected payload key %q", key)
		}
		if !reflect.DeepEqual(actualValue, expectedValue) {
			t.Fatalf("expected payload[%q] to be %#v, got %#v", key, expectedValue, actualValue)
		}
	}
}

// TestHandleAppState_DeviceWebhookOnly_ForwardsLabelEvent verifies that label appstate
// events are forwarded when only a device-specific webhook is configured and no global
// webhook is set. Regression test for the leftover global-webhook gate in handleAppState
// that the per-device webhook feature (#671) removed from every other handler.
func TestHandleAppState_DeviceWebhookOnly_ForwardsLabelEvent(t *testing.T) {
	// The package logger is normally initialized by InitWaDB, which unit tests don't run.
	if log == nil {
		log = waLog.Noop
	}

	originalWebhooks := config.WhatsappWebhook
	config.WhatsappWebhook = nil
	defer func() { config.WhatsappWebhook = originalWebhooks }()

	deviceWebhookURL := "https://device-only-webhook.example.com"
	originalStorageForTest := webhookStorageForTest
	webhookStorageForTest = func(deviceJID string) (*chatstorage.DeviceRecord, error) {
		return &chatstorage.DeviceRecord{
			DeviceID:   deviceJID,
			WebhookURL: &deviceWebhookURL,
		}, nil
	}
	defer func() { webhookStorageForTest = originalStorageForTest }()

	called := make(chan string, 1)
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(_ context.Context, _ map[string]any, url string, _ *chatstorage.DeviceWebhookConfig) error {
		called <- url
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	evt := &events.AppState{
		Index: []string{"label_edit", "9"},
		SyncActionValue: &waSyncAction.SyncActionValue{
			LabelEditAction: &waSyncAction.LabelEditAction{
				Name: proto.String("Accounts"),
			},
		},
	}

	handleAppState(context.Background(), evt, "device_1", nil)

	select {
	case url := <-called:
		if url != deviceWebhookURL {
			t.Fatalf("expected forward to device webhook %s, got %s", deviceWebhookURL, url)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("label appstate event was not forwarded when only a device webhook is configured")
	}
}

func TestLabelRemovalWebhookPairsAliases(t *testing.T) {
	pn := types.NewJID("628111", types.DefaultUserServer)
	lid := types.NewJID("123", types.HiddenUserServer)
	client := &whatsmeow.Client{Store: &store.Device{LIDs: &chatDisplayNameLIDStore{pn: pn, lid: lid}}}
	oldURLs, oldSubmit := config.WhatsappWebhook, submitWebhookFn
	t.Cleanup(func() { config.WhatsappWebhook, submitWebhookFn = oldURLs, oldSubmit })
	config.WhatsappWebhook = []string{"https://example.com"}
	var calls atomic.Int32
	submitWebhookFn = func(context.Context, map[string]any, string, *chatstorage.DeviceWebhookConfig) error {
		calls.Add(1)
		return nil
	}
	send := func(chat types.JID, ms int64, labeled bool) error {
		evt := &events.AppState{
			Index: []string{appstate.IndexLabelAssociationChat, "7", chat.String()},
			SyncActionValue: &waSyncAction.SyncActionValue{
				Timestamp:              proto.Int64(ms),
				LabelAssociationAction: &waSyncAction.LabelAssociationAction{Labeled: proto.Bool(labeled)},
			},
		}
		return forwardLabelAppStateToWebhook(t.Context(), evt, "628999@s.whatsapp.net", client)
	}
	for i, pair := range [][2]types.JID{{pn, lid}, {lid, pn}} {
		ms := int64(100 + i)
		require.NoError(t, send(pair[0], ms, false))
		require.NoError(t, send(pair[1], ms, false))
		require.EqualValues(t, 1, calls.Swap(0))
	}
	// An unrelated chat and an addition must not consume the matching removal.
	require.NoError(t, send(pn, 110, false))
	require.NoError(t, send(types.NewJID("628222", types.DefaultUserServer), 110, false))
	require.NoError(t, send(lid, 110, true))
	require.NoError(t, send(lid, 110, false))
	require.EqualValues(t, 3, calls.Swap(0))

	require.NoError(t, send(lid, 0, false))
	require.NoError(t, send(pn, 0, false))
	require.NoError(t, send(pn, 123, true))
	require.NoError(t, send(lid, 123, true))
	require.EqualValues(t, 4, calls.Swap(0))

	// An ignored LID spelling must not consume the PN removal.
	oldIgnore := config.WhatsappWebhookIgnoreJids
	t.Cleanup(func() { config.WhatsappWebhookIgnoreJids = oldIgnore })
	config.WhatsappWebhookIgnoreJids = []string{"@lid"}
	require.NoError(t, send(lid, 130, false))
	require.NoError(t, send(pn, 130, false))
	require.EqualValues(t, 1, calls.Load())
}
