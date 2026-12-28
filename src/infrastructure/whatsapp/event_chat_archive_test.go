package whatsapp

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func archiveEvent(jid types.JID, archived *bool, fullSync bool) *events.Archive {
	evt := &events.Archive{JID: jid, FromFullSync: fullSync}
	if archived != nil {
		evt.Action = &waSyncAction.ArchiveChatAction{Archived: archived}
	}
	return evt
}

func TestBuildChatArchivePayload(t *testing.T) {
	direct := types.NewJID("5511988887777", types.DefaultUserServer)
	directWithDevice := types.NewADJID("5511988887777", 0, 12)
	group := types.NewJID("120363424051089958", types.GroupServer)
	lid := types.NewJID("223754944819424", types.HiddenUserServer)

	tests := []struct {
		name    string
		evt     *events.Archive
		payload map[string]any
	}{
		{
			name:    "direct chat archived",
			evt:     archiveEvent(direct, proto.Bool(true), false),
			payload: map[string]any{"chat_id": "5511988887777@s.whatsapp.net", "archived": true, "from_full_sync": false},
		},
		{
			name:    "device suffix is stripped",
			evt:     archiveEvent(directWithDevice, proto.Bool(true), false),
			payload: map[string]any{"chat_id": "5511988887777@s.whatsapp.net", "archived": true, "from_full_sync": false},
		},
		{
			name:    "group stays @g.us",
			evt:     archiveEvent(group, proto.Bool(true), false),
			payload: map[string]any{"chat_id": "120363424051089958@g.us", "archived": true, "from_full_sync": false},
		},
		{
			name:    "unarchived",
			evt:     archiveEvent(direct, proto.Bool(false), false),
			payload: map[string]any{"chat_id": "5511988887777@s.whatsapp.net", "archived": false, "from_full_sync": false},
		},
		{
			name:    "from full sync",
			evt:     archiveEvent(direct, proto.Bool(true), true),
			payload: map[string]any{"chat_id": "5511988887777@s.whatsapp.net", "archived": true, "from_full_sync": true},
		},
		{
			name: "unresolved lid is sent as lid",
			evt:  archiveEvent(lid, proto.Bool(true), false),
			payload: map[string]any{
				"chat_id":        "223754944819424@lid",
				"chat_lid":       "223754944819424@lid",
				"archived":       true,
				"from_full_sync": false,
			},
		},
		{name: "nil event", evt: nil},
		{name: "no action", evt: &events.Archive{JID: direct}},
		{name: "no archived flag", evt: &events.Archive{JID: direct, Action: &waSyncAction.ArchiveChatAction{}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := buildChatArchivePayload(context.Background(), tt.evt, nil)
			if tt.payload == nil {
				if payload != nil {
					t.Fatalf("expected no payload, got %#v", payload)
				}
				return
			}
			assertPayloadEqual(t, payload, tt.payload)
		})
	}
}

func TestChatArchiveTimestamp(t *testing.T) {
	t.Run("device timestamp in UTC", func(t *testing.T) {
		at := time.Date(2026, 11, 30, 18, 40, 12, 345*int(time.Millisecond), time.FixedZone("BRT", -3*3600))
		if got := chatArchiveTimestamp(&events.Archive{Timestamp: at}); got != "2026-11-30T21:40:12.345Z" {
			t.Fatalf("expected 2026-11-30T21:40:12.345Z, got %q", got)
		}
	})

	for _, tt := range []struct {
		name string
		at   time.Time
	}{
		{name: "zero timestamp falls back to now", at: time.Time{}},
		{name: "epoch from a missing WhatsApp timestamp falls back to now", at: time.UnixMilli(0)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := time.Now().UTC().Truncate(time.Second)
			parsed, err := time.Parse(time.RFC3339, chatArchiveTimestamp(&events.Archive{Timestamp: tt.at}))
			if err != nil {
				t.Fatalf("expected RFC3339 timestamp: %v", err)
			}
			if parsed.Before(before) {
				t.Fatalf("expected fallback timestamp >= %v, got %v", before, parsed)
			}
		})
	}
}

type archiveRepoSpy struct {
	domainChatStorage.IChatStorageRepository
	storeChatCalls int
}

func (r *archiveRepoSpy) GetChatByDevice(_, _ string) (*domainChatStorage.Chat, error) {
	return nil, nil
}

func (r *archiveRepoSpy) StoreChat(*domainChatStorage.Chat) error {
	r.storeChatCalls++
	return nil
}

// The webhook goes out for archive and unarchive even when the chat is not in
// chat storage, which handleArchive skips.
func TestHandleArchiveEvent_ForwardsWhenChatNotStored(t *testing.T) {
	if log == nil {
		log = waLog.Noop
	}

	originalWebhooks := config.WhatsappWebhook
	originalEvents := config.WhatsappWebhookEvents
	config.WhatsappWebhook = []string{"https://archive-webhook.example.com"}
	config.WhatsappWebhookEvents = []string{EventTypeChatArchive}
	defer func() {
		config.WhatsappWebhook = originalWebhooks
		config.WhatsappWebhookEvents = originalEvents
	}()

	originalStorageForTest := webhookStorageForTest
	webhookStorageForTest = func(string) (*domainChatStorage.DeviceRecord, error) { return nil, nil }
	defer func() { webhookStorageForTest = originalStorageForTest }()

	sent := make(chan map[string]any, 1)
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *domainChatStorage.DeviceWebhookConfig) error {
		sent <- payload
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	ownJID := types.NewADJID("5511999999999", 0, 3)
	client := &whatsmeow.Client{Store: &store.Device{ID: &ownJID}}

	for _, archived := range []bool{true, false} {
		name := "archive"
		if !archived {
			name = "unarchive"
		}
		t.Run(name, func(t *testing.T) {
			repo := &archiveRepoSpy{}
			evt := archiveEvent(types.NewJID("5511988887777", types.DefaultUserServer), proto.Bool(archived), false)
			evt.Timestamp = time.Date(2026, 11, 30, 21, 40, 12, 0, time.UTC)

			handleArchiveEvent(context.Background(), evt, "5511999999999@s.whatsapp.net", repo, client)

			// DisconnectAll drains incomingMessageTasks, so the delivery must
			// have finished once that wait group is released.
			drained := make(chan struct{})
			go func() {
				incomingMessageTasks.Wait()
				close(drained)
			}()
			select {
			case <-drained:
			case <-time.After(2 * time.Second):
				t.Fatal("chat.archive delivery did not finish within the shutdown drain")
			}

			select {
			case body := <-sent:
				if repo.storeChatCalls != 0 {
					t.Fatalf("expected chat storage to stay untouched, got %d StoreChat calls", repo.storeChatCalls)
				}
				if body["event"] != "chat.archive" || body["timestamp"] != "2026-11-30T21:40:12.000Z" || body["device_jid"] != "5511999999999@s.whatsapp.net" {
					t.Fatalf("unexpected envelope: %#v", body)
				}
				assertPayloadEqual(t, body["payload"].(map[string]any), map[string]any{
					"chat_id":        "5511988887777@s.whatsapp.net",
					"archived":       archived,
					"from_full_sync": false,
				})
				example, _ := json.MarshalIndent(body, "", "  ")
				t.Logf("chat.archive webhook body:\n%s", example)
			default:
				t.Fatal("chat.archive was not delivered inside the tracked webhook pool")
			}
		})
	}
	// A missing timestamp refers to receipt, even when admission has to wait.
	synctest.Test(t, func(t *testing.T) {
		original := messageWebhookSlots
		messageWebhookSlots = make(chan struct{}, 1)
		defer func() { messageWebhookSlots = original }()
		messageWebhookSlots <- struct{}{}
		go func() {
			time.Sleep(time.Second)
			<-messageWebhookSlots
		}()
		evt := archiveEvent(types.NewJID("5511988887777", types.DefaultUserServer), proto.Bool(true), false)
		evt.Timestamp = time.UnixMilli(0)
		want := time.Now().UTC().Format(chatArchiveTimeLayout)
		handleArchiveEvent(t.Context(), evt, "5511999999999@s.whatsapp.net", &archiveRepoSpy{}, client)
		incomingMessageTasks.Wait()
		if len(sent) != 1 {
			t.Fatal("missing archive webhook after drain")
		}
		if got := (<-sent)["timestamp"]; got != want {
			t.Fatalf("archive timestamp = %v, want receipt time %s", got, want)
		}
	})
}

func TestChatArchiveIsFilteredByEventListAndIgnoredJIDs(t *testing.T) {
	payload := map[string]any{
		"event":      EventTypeChatArchive,
		"device_jid": "org_1",
		"payload":    map[string]any{"chat_id": "120363424051089958@g.us", "archived": true, "from_full_sync": false},
	}

	if !runIgnoreJidForward(t, nil, EventTypeChatArchive, payload) {
		t.Fatal("chat.archive should be forwarded when no ignore list is set")
	}
	if runIgnoreJidForward(t, []string{"@g.us"}, EventTypeChatArchive, payload) {
		t.Fatal("chat.archive for a group should be dropped by the @g.us ignore rule")
	}

	originalEvents := config.WhatsappWebhookEvents
	config.WhatsappWebhookEvents = []string{"message"}
	defer func() { config.WhatsappWebhookEvents = originalEvents }()
	if isEventWhitelistedForDevice("chat.archive", nil) {
		t.Fatal("chat.archive should be filtered out when WHATSAPP_WEBHOOK_EVENTS omits it")
	}
	if !isEventWhitelistedForDevice("chat.archive", &domainChatStorage.DeviceWebhookConfig{WebhookEvents: "message, chat.archive"}) {
		t.Fatal("chat.archive should pass a device event list that includes it")
	}
}
