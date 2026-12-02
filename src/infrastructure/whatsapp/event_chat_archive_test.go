package whatsapp

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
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

	t.Run("zero timestamp falls back to now", func(t *testing.T) {
		before := time.Now().UTC().Truncate(time.Second)
		parsed, err := time.Parse(time.RFC3339, chatArchiveTimestamp(&events.Archive{}))
		if err != nil {
			t.Fatalf("expected RFC3339 timestamp: %v", err)
		}
		if parsed.Before(before) {
			t.Fatalf("expected fallback timestamp >= %v, got %v", before, parsed)
		}
	})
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

// The webhook goes out even when the chat is not in chat storage, which
// handleArchive skips.
func TestHandleArchiveEvent_ForwardsWhenChatNotStored(t *testing.T) {
	if log == nil {
		log = waLog.Noop
	}

	originalWebhooks := config.WhatsappWebhook
	originalEvents := config.WhatsappWebhookEvents
	config.WhatsappWebhook = []string{"https://archive-webhook.example.com"}
	config.WhatsappWebhookEvents = []string{"chat.archive"}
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
	repo := &archiveRepoSpy{}
	evt := archiveEvent(types.NewJID("5511988887777", types.DefaultUserServer), proto.Bool(true), false)
	evt.Timestamp = time.Date(2026, 11, 30, 21, 40, 12, 0, time.UTC)

	handleArchiveEvent(context.Background(), evt, "5511999999999@s.whatsapp.net", repo, client)

	select {
	case body := <-sent:
		if repo.storeChatCalls != 0 {
			t.Fatalf("expected chat storage to stay untouched, got %d StoreChat calls", repo.storeChatCalls)
		}
		if body["event"] != "chat.archive" || body["timestamp"] != "2026-11-30T21:40:12.000Z" || body["device_id"] != "5511999999999@s.whatsapp.net" {
			t.Fatalf("unexpected envelope: %#v", body)
		}
		assertPayloadEqual(t, body["payload"].(map[string]any), map[string]any{
			"chat_id":        "5511988887777@s.whatsapp.net",
			"archived":       true,
			"from_full_sync": false,
		})
		example, _ := json.MarshalIndent(body, "", "  ")
		t.Logf("chat.archive webhook body:\n%s", example)
	case <-time.After(2 * time.Second):
		t.Fatal("chat.archive was not forwarded for a chat missing from chat storage")
	}
}

// An unarchive must not overtake an archive whose delivery is slow, or the
// receiver ends up with the chat archived.
func TestHandleArchiveEvent_DeliversInOrderWhenFirstIsDelayed(t *testing.T) {
	if log == nil {
		log = waLog.Noop
	}

	originalWebhooks := config.WhatsappWebhook
	originalEvents := config.WhatsappWebhookEvents
	config.WhatsappWebhook = []string{"https://archive-webhook.example.com"}
	config.WhatsappWebhookEvents = []string{"chat.archive"}
	defer func() {
		config.WhatsappWebhook = originalWebhooks
		config.WhatsappWebhookEvents = originalEvents
	}()

	originalStorageForTest := webhookStorageForTest
	webhookStorageForTest = func(string) (*domainChatStorage.DeviceRecord, error) { return nil, nil }
	defer func() { webhookStorageForTest = originalStorageForTest }()

	var mu sync.Mutex
	var delivered []bool
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	allDone := make(chan struct{})
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *domainChatStorage.DeviceWebhookConfig) error {
		archived := payload["payload"].(map[string]any)["archived"].(bool)
		if archived {
			close(firstStarted)
			<-releaseFirst // stands in for an endpoint stuck in retry backoff
		}
		mu.Lock()
		delivered = append(delivered, archived)
		if len(delivered) == 2 {
			close(allDone)
		}
		mu.Unlock()
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	ownJID := types.NewADJID("5511999999999", 0, 3)
	client := &whatsmeow.Client{Store: &store.Device{ID: &ownJID}}
	chat := types.NewJID("5511988887777", types.DefaultUserServer)
	deviceID := "5511999999999@s.whatsapp.net"

	handleArchiveEvent(context.Background(), archiveEvent(chat, proto.Bool(true), false), deviceID, &archiveRepoSpy{}, client)
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("archive delivery did not start")
	}
	handleArchiveEvent(context.Background(), archiveEvent(chat, proto.Bool(false), false), deviceID, &archiveRepoSpy{}, client)

	// Give the unarchive time to overtake if it were not queued behind.
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	early := len(delivered)
	mu.Unlock()
	if early != 0 {
		t.Fatalf("unarchive was delivered while the archive was still pending: %v", delivered)
	}
	close(releaseFirst)

	select {
	case <-allDone:
	case <-time.After(2 * time.Second):
		t.Fatal("both deliveries did not complete")
	}
	if delivered[0] != true || delivered[1] != false {
		t.Fatalf("expected archive then unarchive, got %v", delivered)
	}
}

func waitQueueIdle(t *testing.T, q *orderedWebhookQueue) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		q.mu.Lock()
		n := len(q.keys)
		q.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected idle queue to drop its keys, still has %d", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOrderedWebhookQueue_KeysRunIndependently(t *testing.T) {
	q := newOrderedWebhookQueue(10)
	block := make(chan struct{})
	otherDone := make(chan struct{})

	q.Go("slot-a", "", func() { <-block })
	q.Go("slot-b", "", func() { close(otherDone) })

	select {
	case <-otherDone:
	case <-time.After(2 * time.Second):
		t.Fatal("a slow delivery for one slot held back another slot")
	}
	close(block)
	waitQueueIdle(t, q)
}

// Only the latest waiting change of a chat is delivered; the one already
// running is not dropped, and other chats keep their place.
func TestOrderedWebhookQueue_CoalescesWaitingChangesOfAChat(t *testing.T) {
	q := newOrderedWebhookQueue(10)
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var ran []string
	record := func(name string) func() {
		return func() {
			mu.Lock()
			ran = append(ran, name)
			mu.Unlock()
		}
	}

	q.Go("slot", "chat-1", func() {
		close(started)
		<-release
		record("chat-1 archive")()
	})
	<-started
	q.Go("slot", "chat-1", record("chat-1 unarchive"))
	q.Go("slot", "chat-2", record("chat-2 archive"))
	q.Go("slot", "chat-1", record("chat-1 archive again"))
	close(release)
	waitQueueIdle(t, q)

	want := []string{"chat-1 archive", "chat-2 archive", "chat-1 archive again"}
	if len(ran) != len(want) {
		t.Fatalf("expected %v, got %v", want, ran)
	}
	for i := range want {
		if ran[i] != want[i] {
			t.Fatalf("expected %v, got %v", want, ran)
		}
	}
}

func TestOrderedWebhookQueue_RefusesWhenFull(t *testing.T) {
	q := newOrderedWebhookQueue(2)
	started := make(chan struct{})
	release := make(chan struct{})

	if !q.Go("slot", "chat-0", func() { close(started); <-release }) {
		t.Fatal("first delivery should be queued")
	}
	<-started
	if !q.Go("slot", "chat-1", func() {}) || !q.Go("slot", "chat-2", func() {}) {
		t.Fatal("deliveries under the limit should be queued")
	}
	if q.Go("slot", "chat-3", func() {}) {
		t.Fatal("a delivery over the limit should be refused")
	}
	if !q.Go("slot", "chat-2", func() {}) {
		t.Fatal("a newer change of a waiting chat replaces it and fits")
	}
	if !q.Go("other-slot", "chat-3", func() {}) {
		t.Fatal("another slot has its own limit")
	}
	close(release)
	waitQueueIdle(t, q)
}

func TestChatArchiveIsFilteredByEventListAndIgnoredJIDs(t *testing.T) {
	payload := map[string]any{
		"event":     "chat.archive",
		"device_id": "org_1",
		"payload":   map[string]any{"chat_id": "120363424051089958@g.us", "archived": true, "from_full_sync": false},
	}

	if !runIgnoreJidForward(t, nil, "chat.archive", payload) {
		t.Fatal("chat.archive should be forwarded when no ignore list is set")
	}
	if runIgnoreJidForward(t, []string{"@g.us"}, "chat.archive", payload) {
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

// A delivery waiting in the queue looks up the webhook policy of the slot that
// received the event, even if the slot was re-paired meanwhile.
func TestQueuedChatArchiveUsesSlotIdentityFromWhenItWasQueued(t *testing.T) {
	if log == nil {
		log = waLog.Noop
	}

	originalWebhooks := config.WhatsappWebhook
	originalEvents := config.WhatsappWebhookEvents
	config.WhatsappWebhook = []string{"https://archive-webhook.example.com"}
	config.WhatsappWebhookEvents = []string{"chat.archive"}
	defer func() {
		config.WhatsappWebhook = originalWebhooks
		config.WhatsappWebhookEvents = originalEvents
	}()

	var lookupMu sync.Mutex
	var lookups []string
	originalStorageForTest := webhookStorageForTest
	webhookStorageForTest = func(jid string) (*domainChatStorage.DeviceRecord, error) {
		lookupMu.Lock()
		lookups = append(lookups, jid)
		lookupMu.Unlock()
		return nil, nil
	}
	defer func() { webhookStorageForTest = originalStorageForTest }()

	started := make(chan struct{})
	release := make(chan struct{})
	delivered := make(chan struct{}, 2)
	originalSubmit := submitWebhookFn
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *domainChatStorage.DeviceWebhookConfig) error {
		if payload["payload"].(map[string]any)["archived"].(bool) {
			close(started)
			<-release
		}
		delivered <- struct{}{}
		return nil
	}
	defer func() { submitWebhookFn = originalSubmit }()

	bare := "5511999999999@s.whatsapp.net"
	inst := &DeviceInstance{id: "slot-archive", jid: bare, adJID: "5511999999999:3@s.whatsapp.net", createdAt: time.Now()}
	ctx := ContextWithDevice(context.Background(), inst)
	ownJID := types.NewADJID("5511999999999", 0, 3)
	client := &whatsmeow.Client{Store: &store.Device{ID: &ownJID}}
	chat := types.NewJID("5511988887777", types.DefaultUserServer)

	handleArchiveEvent(ctx, archiveEvent(chat, proto.Bool(true), false), bare, &archiveRepoSpy{}, client)
	<-started
	handleArchiveEvent(ctx, archiveEvent(chat, proto.Bool(false), false), bare, &archiveRepoSpy{}, client)

	// Re-paired while the unarchive waits.
	inst.mu.Lock()
	inst.adJID = "5511999999999:9@s.whatsapp.net"
	inst.mu.Unlock()
	close(release)

	for i := 0; i < 2; i++ {
		select {
		case <-delivered:
		case <-time.After(2 * time.Second):
			t.Fatal("deliveries did not complete")
		}
	}

	lookupMu.Lock()
	defer lookupMu.Unlock()
	for _, jid := range lookups {
		if jid == "5511999999999:9@s.whatsapp.net" {
			t.Fatalf("queued delivery looked up the re-paired identity: %v", lookups)
		}
	}
	original := 0
	for _, jid := range lookups {
		if jid == "5511999999999:3@s.whatsapp.net" {
			original++
		}
	}
	if original != 2 {
		t.Fatalf("expected both deliveries to look up the original companion, got %v", lookups)
	}
}
