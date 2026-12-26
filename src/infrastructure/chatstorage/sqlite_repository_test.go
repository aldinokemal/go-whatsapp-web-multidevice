package chatstorage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func newTestSQLiteRepository(t *testing.T) *SQLiteRepository {
	t.Helper()

	// Throwaway database: skip the fsyncs that dominate the schema migrations.
	db, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "chatstorage.db")+"?_synchronous=OFF&_journal_mode=MEMORY")
	if err != nil {
		t.Fatalf("open sqlite database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	repo := &SQLiteRepository{db: db}
	if err := repo.InitializeSchema(); err != nil {
		t.Fatalf("initialize schema: %v", err)
	}
	return repo
}

func TestStoreChatRetriesAfterCancelledPreparation(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	chat := &domainChatStorage.Chat{DeviceID: "device", JID: "123@s.whatsapp.net", Name: "First", LastMessageTime: time.Now()}
	if err := repo.StoreChatContext(ctx, chat); !errors.Is(err, context.Canceled) {
		t.Fatalf("first write = %v, want cancellation", err)
	}
	for _, name := range []string{"First", "Second"} {
		chat.Name = name
		if err := repo.StoreChatContext(t.Context(), chat); err != nil {
			t.Fatal(err)
		}
		got, err := repo.GetChatByDevice(chat.DeviceID, chat.JID)
		if err != nil || got == nil || got.Name != name {
			t.Fatalf("after storing %q, got %+v, %v", name, got, err)
		}
	}
}

func TestStoreChatPreservesNewerActivity(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	latest := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, jid := range []string{"123@s.whatsapp.net", "123@g.us"} {
		legacy := latest.In(time.FixedZone("EST", -5*3600))
		chat := &domainChatStorage.Chat{DeviceID: "sender", JID: jid, LastMessageTime: legacy}
		if err := repo.StoreChat(chat); err != nil {
			t.Fatal(err)
		}
		chat.LastMessageTime = latest.Add(-time.Second).In(time.FixedZone("WIB", 7*3600))
		chat.Archived = true
		if err := repo.StoreChat(chat); err != nil {
			t.Fatal(err)
		}
		// GetChats sorts the stored value alongside untouched legacy rows.
		var preserved bool
		err := repo.db.QueryRow("SELECT last_message_time = ? FROM chats WHERE jid = ? AND device_id = ?", legacy, jid, chat.DeviceID).Scan(&preserved)
		if err != nil || !preserved {
			t.Fatalf("activity format changed for %s: %v", jid, err)
		}
		got, err := repo.GetChatByDevice(chat.DeviceID, jid)
		if err != nil || got == nil || !got.LastMessageTime.Equal(latest) || !got.Archived {
			t.Fatalf("out-of-order update for %s: %+v, %v", jid, got, err)
		}
	}
}

func TestGroupSubjectStoreChatAndRename(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const group = "12345@g.us"
	when := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, device := range []string{"device-a", "device-b"} {
		if err := repo.StoreChat(&domainChatStorage.Chat{DeviceID: device, JID: group, Name: "Group 12345", LastMessageTime: when, EphemeralExpiration: 42, Archived: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.StoreChat(&domainChatStorage.Chat{DeviceID: "device-a", JID: group, Name: "Pat's book club", LastMessageTime: when}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetChatByDevice("device-a", group)
	if err != nil || got == nil || got.Name != "Pat's book club" {
		t.Fatalf("placeholder healing: %+v, %v", got, err)
	}
	// A stale snapshot must not replace the healed subject, even if it has a
	// different, apparently meaningful name. Non-name metadata still updates.
	later := when.Add(time.Minute)
	for _, candidate := range []string{"Group 12345", "12345@g.us", "", "Stale subject"} {
		if err := repo.StoreChat(&domainChatStorage.Chat{DeviceID: "device-a", JID: group, Name: candidate, LastMessageTime: later, EphemeralExpiration: 42, Archived: true}); err != nil {
			t.Fatal(err)
		}
	}
	got, err = repo.GetChatByDevice("device-a", group)
	if err != nil || got == nil || got.Name != "Pat's book club" || !got.LastMessageTime.Equal(later) {
		t.Fatalf("stale fallback changed group: %+v, %v", got, err)
	}
	beforeCreated, beforeUpdated := got.CreatedAt, got.UpdatedAt
	if applied, err := repo.UpdateGroupSubject("device-a", group, "Pat's reading group"); err != nil || !applied {
		t.Fatalf("rename applied=%v: %v", applied, err)
	}
	// A late response can heal only a placeholder.
	if err := repo.FillGroupSubject("device-a", group, "Stale lookup"); err != nil {
		t.Fatal(err)
	}
	got, err = repo.GetChatByDevice("device-a", group)
	if err != nil || got == nil || got.Name != "Pat's reading group" || !got.CreatedAt.Equal(beforeCreated) || got.UpdatedAt.Before(beforeUpdated) || !got.LastMessageTime.Equal(later) || got.EphemeralExpiration != 42 || !got.Archived {
		t.Fatalf("rename changed other fields: %+v, %v", got, err)
	}
	other, err := repo.GetChatByDevice("device-b", group)
	if err != nil || other == nil || other.Name != "Group 12345" {
		t.Fatalf("other device changed: %+v, %v", other, err)
	}
	if applied, err := repo.UpdateGroupSubject("device-a", "missing@g.us", "No insert"); err != nil || applied {
		t.Fatalf("missing row applied=%v: %v", applied, err)
	}
	missing, err := repo.GetChatByDevice("device-a", "missing@g.us")
	if err != nil || missing != nil {
		t.Fatalf("rename inserted missing row: %+v, %v", missing, err)
	}
}

func TestGroupSubjectHealsLegacyIDNames(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const jid = "12345@g.us"
	if err := repo.StoreChat(&domainChatStorage.Chat{DeviceID: "a", JID: "12345@s.whatsapp.net", Name: "12345"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		device, fallback string
		useFill          bool
	}{
		{"a", jid, true}, {"b", "12345", true}, {"c", jid, false}, {"d", "12345", false},
		{"e", "Group 12345", true}, {"f", "", true},
	} {
		chat := &domainChatStorage.Chat{DeviceID: tc.device, JID: jid, Name: tc.fallback, LastMessageTime: time.Now()}
		if err := repo.StoreChat(chat); err != nil {
			t.Fatal(err)
		}
		filter := &domainChatStorage.ChatFilter{DeviceID: tc.device, UnnamedGroups: true}
		if rows, err := repo.GetChats(filter); err != nil || len(rows) != 1 || rows[0].JID != jid || rows[0].DeviceID != tc.device {
			t.Fatalf("unnamed groups for %s: %v, %v", tc.device, rows, err)
		}
		if tc.useFill {
			if err := repo.FillGroupSubject(tc.device, jid, "Real subject"); err != nil {
				t.Fatal(err)
			}
		} else {
			chat.Name = "Real subject"
			if err := repo.StoreChat(chat); err != nil {
				t.Fatal(err)
			}
		}
		got, err := repo.GetChatByDevice(tc.device, jid)
		if err != nil || got == nil || got.Name != "Real subject" {
			t.Fatalf("heal %q: %+v, %v", tc.fallback, got, err)
		}
		if rows, err := repo.GetChats(filter); err != nil || len(rows) != 0 {
			t.Fatalf("group still unnamed: %v, %v", rows, err)
		}
		if rows, err := repo.GetChats(&domainChatStorage.ChatFilter{DeviceID: tc.device, SearchName: "subject"}); err != nil || len(rows) != 1 || rows[0].JID != jid {
			t.Fatalf("search by group name: %v, %v", rows, err)
		}
	}
}

func TestGroupSubjectInsertConflictDoesNotOverwrite(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const group = "12345@g.us"
	// A write originating from an earlier read of a missing chat must still
	// preserve the subject written by another operation before its insert.
	if err := repo.StoreChat(&domainChatStorage.Chat{DeviceID: "device-a", JID: group, Name: "Latest subject"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if err := repo.StoreChat(&domainChatStorage.Chat{DeviceID: "device-a", JID: group, Name: "Group 12345"}); err != nil {
			t.Fatalf("conflict write %d: %v", i, err)
		}
	}
	got, err := repo.GetChatByDevice("device-a", group)
	if err != nil || got == nil || got.Name != "Latest subject" {
		t.Fatalf("conflict replaced subject: %+v, %v", got, err)
	}
}
func TestSQLiteRepositoryInitializesMessageReactionsSchema(t *testing.T) {
	repo := newTestSQLiteRepository(t)

	var tableName string
	err := repo.db.QueryRow(`
		SELECT name
		FROM sqlite_master
		WHERE type = 'table' AND name = 'message_reactions'
	`).Scan(&tableName)
	if err != nil {
		t.Fatalf("expected message_reactions table to exist: %v", err)
	}
	if tableName != "message_reactions" {
		t.Fatalf("expected message_reactions table, got %q", tableName)
	}
}

func TestCreateMessageFromMeKeepsPeerChatName(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	accountJID := types.NewJID("15550101000", types.DefaultUserServer)
	peerJID := types.NewJID("15550102000", types.DefaultUserServer)
	timestamp := time.Date(2026, time.September, 2, 15, 30, 0, 0, time.UTC)

	if err := repo.StoreChat(&domainChatStorage.Chat{
		DeviceID:        accountJID.String(),
		JID:             peerJID.String(),
		Name:            peerJID.User,
		LastMessageTime: timestamp.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("store peer chat: %v", err)
	}

	ctx := whatsapp.ContextWithDevice(
		context.Background(),
		whatsapp.NewDeviceInstance(accountJID.String(), nil, repo),
	)
	event := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     peerJID,
				Sender:   accountJID,
				IsFromMe: true,
			},
			ID:        "outgoing-message-1",
			PushName:  "Alice Smith",
			Timestamp: timestamp,
		},
		Message: &waE2E.Message{Conversation: proto.String("Hello Bob")},
	}

	if err := whatsapp.StoreMessageEvent(ctx, repo, event); err != nil {
		t.Fatalf("create outgoing message: %v", err)
	}

	chat, err := repo.GetChatByDevice(accountJID.String(), peerJID.String())
	if err != nil {
		t.Fatalf("get peer chat: %v", err)
	}
	if chat == nil {
		t.Fatal("expected peer chat")
	}
	if chat.Name != peerJID.User {
		t.Fatalf("outgoing message changed peer chat name to %q, want %q", chat.Name, peerJID.User)
	}
}

func TestSQLiteRepositoryGetsDeviceWebhookConfigByJID(t *testing.T) {
	repo := newTestSQLiteRepository(t)

	webhookURL := "https://device-webhook.example.com"
	if err := repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{
		DeviceID:    "session-a",
		DisplayName: "Session A",
		JID:         "628123456789@s.whatsapp.net",
	}); err != nil {
		t.Fatalf("save device record: %v", err)
	}

	if _, err := repo.PatchDeviceWebhookConfig(t.Context(), "session-a", domainChatStorage.DeviceWebhookPatch{
		WebhookURL:                &webhookURL,
		WebhookSecret:             new("device-secret"),
		WebhookEvents:             new("message,message.ack"),
		WebhookInsecureSkipVerify: new(true),
	}); err != nil {
		t.Fatalf("set device webhook config: %v", err)
	}

	record, err := repo.GetDeviceRecordByJID("628123456789@s.whatsapp.net")
	if err != nil {
		t.Fatalf("get device record by jid: %v", err)
	}
	if record == nil {
		t.Fatal("expected device record")
	}
	if record.DeviceID != "session-a" {
		t.Fatalf("expected session-a, got %q", record.DeviceID)
	}
	if record.WebhookURL == nil || *record.WebhookURL != webhookURL {
		t.Fatalf("expected webhook URL %q, got %v", webhookURL, record.WebhookURL)
	}
	if record.WebhookSecret != "device-secret" {
		t.Fatalf("expected device secret, got %q", record.WebhookSecret)
	}
	if record.WebhookEvents != "message,message.ack" {
		t.Fatalf("expected webhook events, got %q", record.WebhookEvents)
	}
	if !record.WebhookInsecureSkipVerify {
		t.Fatal("expected insecure skip verify to be true")
	}
}

func TestSQLiteRepositoryPatchDeviceWebhookConfigReturnsErrNoRowsForMissingDevice(t *testing.T) {
	repo := newTestSQLiteRepository(t)

	webhookURL := "https://device-webhook.example.com"
	_, err := repo.PatchDeviceWebhookConfig(t.Context(), "missing-device", domainChatStorage.DeviceWebhookPatch{
		WebhookURL: &webhookURL,
	})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing device, got %v", err)
	}
}

func TestSQLiteRepositoryStoresUpdatesRemovesAndHydratesReactions(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	otherDeviceID := "device-b@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	now := time.Date(2026, time.May, 16, 8, 0, 0, 0, time.UTC)

	seedChatMessage(t, repo, deviceID, chatJID, "msg-1", "hello reaction", now)
	seedChatMessage(t, repo, otherDeviceID, chatJID, "msg-1", "hello other device", now)

	if err := repo.StoreReaction(&domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    chatJID,
		DeviceID:   deviceID,
		ReactorJID: "628111111111@s.whatsapp.net",
		Emoji:      "\U0001f44d",
		IsFromMe:   false,
		Timestamp:  now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("store reaction: %v", err)
	}
	if err := repo.StoreReaction(&domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    chatJID,
		DeviceID:   otherDeviceID,
		ReactorJID: "628222222222@s.whatsapp.net",
		Emoji:      "\U0001f525",
		IsFromMe:   false,
		Timestamp:  now.Add(2 * time.Minute),
	}); err != nil {
		t.Fatalf("store other device reaction: %v", err)
	}

	messages := getMessagesForTest(t, repo, deviceID, chatJID)
	if got := len(messages[0].Reactions); got != 1 {
		t.Fatalf("expected one device-scoped reaction, got %d", got)
	}
	if got := messages[0].Reactions[0].Emoji; got != "\U0001f44d" {
		t.Fatalf("expected hydrated thumbs-up reaction, got %q", got)
	}

	if err := repo.StoreReaction(&domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    chatJID,
		DeviceID:   deviceID,
		ReactorJID: "628111111111@s.whatsapp.net",
		Emoji:      "\U0001f525",
		IsFromMe:   false,
		Timestamp:  now.Add(3 * time.Minute),
	}); err != nil {
		t.Fatalf("update reaction: %v", err)
	}

	messages = getMessagesForTest(t, repo, deviceID, chatJID)
	if got := len(messages[0].Reactions); got != 1 {
		t.Fatalf("expected one updated reaction, got %d", got)
	}
	if got := messages[0].Reactions[0].Emoji; got != "\U0001f525" {
		t.Fatalf("expected updated fire reaction, got %q", got)
	}

	searchResults, err := repo.GetMessages(&domainChatStorage.MessageFilter{DeviceID: deviceID, ChatJID: chatJID, Search: "reaction", Limit: 10})
	if err != nil {
		t.Fatalf("search messages: %v", err)
	}
	if got := len(searchResults); got != 1 {
		t.Fatalf("expected one search result, got %d", got)
	}
	if got := len(searchResults[0].Reactions); got != 1 {
		t.Fatalf("expected search result to hydrate reactions, got %d", got)
	}

	if err := repo.StoreReaction(&domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    chatJID,
		DeviceID:   deviceID,
		ReactorJID: "628111111111@s.whatsapp.net",
		Emoji:      "",
		Timestamp:  now.Add(4 * time.Minute),
	}); err != nil {
		t.Fatalf("remove reaction: %v", err)
	}

	messages = getMessagesForTest(t, repo, deviceID, chatJID)
	if got := len(messages[0].Reactions); got != 0 {
		t.Fatalf("expected reaction removal to clear reactions, got %d", got)
	}
}

func TestSQLiteRepositoryStoreHistoryReactionPrecedenceAndTombstone(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	ctx := context.Background()
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	otherChatJID := "628987654321@s.whatsapp.net"
	reactorJID := "628111111111@s.whatsapp.net"
	base := time.Date(2026, time.May, 16, 10, 0, 0, 0, time.UTC)

	seedChatMessage(t, repo, deviceID, chatJID, "msg-1", "hello", base)

	// Live removal at 12:00 stores a tombstone that is invisible to readers.
	if err := repo.StoreReaction(&domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    chatJID,
		DeviceID:   deviceID,
		ReactorJID: reactorJID,
		Emoji:      "",
		Timestamp:  base.Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("store removal tombstone: %v", err)
	}
	if got, err := repo.GetReaction(ctx, &domainChatStorage.Reaction{
		MessageID: "msg-1", ChatJID: chatJID, DeviceID: deviceID, ReactorJID: reactorJID,
	}); err != nil || got != nil {
		t.Fatalf("expected nil reaction for tombstone, got %+v, err=%v", got, err)
	}

	// Older historical reaction at 10:00 must not resurrect the removed reaction.
	if err := repo.StoreHistoryReaction(ctx, &domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    chatJID,
		DeviceID:   deviceID,
		ReactorJID: reactorJID,
		Emoji:      "\U0001f44d",
		Timestamp:  base,
	}); err != nil {
		t.Fatalf("store older history reaction: %v", err)
	}
	if got := len(getMessagesForTest(t, repo, deviceID, chatJID)[0].Reactions); got != 0 {
		t.Fatalf("expected tombstone to block older history reaction, got %d reactions", got)
	}

	// Newer historical reaction at 13:00 replaces the tombstone.
	if err := repo.StoreHistoryReaction(ctx, &domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    chatJID,
		DeviceID:   deviceID,
		ReactorJID: reactorJID,
		Emoji:      "\u2764\ufe0f",
		Timestamp:  base.Add(3 * time.Hour),
	}); err != nil {
		t.Fatalf("store newer history reaction: %v", err)
	}

	// Older historical removal at 11:00 must not delete the 13:00 reaction.
	if err := repo.StoreHistoryReaction(ctx, &domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    chatJID,
		DeviceID:   deviceID,
		ReactorJID: reactorJID,
		Emoji:      "",
		Timestamp:  base.Add(time.Hour),
	}); err != nil {
		t.Fatalf("store older history removal: %v", err)
	}

	// Cross-chat removal must not clobber the reaction in chatJID.
	if err := repo.StoreReaction(&domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    otherChatJID,
		DeviceID:   deviceID,
		ReactorJID: reactorJID,
		Emoji:      "",
		Timestamp:  base.Add(4 * time.Hour),
	}); err != nil {
		t.Fatalf("cross-chat live removal: %v", err)
	}
	if err := repo.StoreHistoryReaction(ctx, &domainChatStorage.Reaction{
		MessageID:  "msg-1",
		ChatJID:    otherChatJID,
		DeviceID:   deviceID,
		ReactorJID: reactorJID,
		Emoji:      "",
		Timestamp:  base.Add(4 * time.Hour),
	}); err != nil {
		t.Fatalf("cross-chat history removal: %v", err)
	}

	got, err := repo.GetReaction(ctx, &domainChatStorage.Reaction{
		MessageID: "msg-1", ChatJID: chatJID, DeviceID: deviceID, ReactorJID: reactorJID,
	})
	if err != nil {
		t.Fatalf("get reaction: %v", err)
	}
	if got == nil || got.Emoji != "\u2764\ufe0f" {
		t.Fatalf("expected heart reaction to survive older and cross-chat removals, got %+v", got)
	}
}

func TestSQLiteRepositoryDeletesReactionsWithMessagesAndDevices(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	otherDeviceID := "device-b@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	now := time.Date(2026, time.May, 16, 8, 0, 0, 0, time.UTC)

	seedChatMessage(t, repo, deviceID, chatJID, "msg-1", "hello", now)
	seedReaction(t, repo, deviceID, chatJID, "msg-1", "628111111111@s.whatsapp.net")
	seedChatMessage(t, repo, otherDeviceID, chatJID, "msg-1", "hello", now)
	seedReaction(t, repo, otherDeviceID, chatJID, "msg-1", "628222222222@s.whatsapp.net")

	if err := repo.DeleteMessageByDevice(deviceID, "msg-1", chatJID); err != nil {
		t.Fatalf("delete message by device: %v", err)
	}
	if got := countMessageReactions(t, repo); got != 1 {
		t.Fatalf("expected only other device reaction to remain, got %d", got)
	}

	if err := repo.PurgeDeviceData(otherDeviceID, otherDeviceID); err != nil {
		t.Fatalf("delete device data: %v", err)
	}
	if got := countMessageReactions(t, repo); got != 0 {
		t.Fatalf("expected device cleanup to delete reactions, got %d", got)
	}
}

func TestStoreSentMessageWithContextRequiresDeviceInContext(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "6289605618749@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	now := time.Date(2026, time.May, 22, 10, 0, 0, 0, time.UTC)

	err := whatsapp.StoreSentMessage(
		context.Background(), repo,
		"msg-sent-1",
		deviceID,
		chatJID,
		"hello from api",
		now,
		nil,
	)
	if err == nil {
		t.Fatal("expected error when storing sent message without device context")
	}
	if !errors.Is(err, domainChatStorage.ErrMissingDeviceContext) {
		t.Fatalf("expected missing device context error, got %v", err)
	}
}

func TestSQLiteRepositoryStoresMessageDirectPath(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	now := time.Date(2026, time.June, 19, 8, 0, 0, 0, time.UTC)
	directPath := "/v/t62.7118-24/media.enc?ccb=11-4"

	if err := repo.StoreChat(&domainChatStorage.Chat{
		DeviceID:        deviceID,
		JID:             chatJID,
		Name:            chatJID,
		LastMessageTime: now,
	}); err != nil {
		t.Fatalf("store chat: %v", err)
	}
	if err := repo.StoreMessage(&domainChatStorage.Message{
		ID:            "msg-media-1",
		ChatJID:       chatJID,
		DeviceID:      deviceID,
		Sender:        "628999999999@s.whatsapp.net",
		Timestamp:     now,
		MediaType:     "image",
		URL:           "https://mmg.whatsapp.net/v/t62.7118-24/media.enc?ccb=11-4",
		DirectPath:    directPath,
		MediaKey:      []byte("media-key"),
		FileSHA256:    []byte("file-sha"),
		FileEncSHA256: []byte("file-enc-sha"),
		FileLength:    1234,
	}); err != nil {
		t.Fatalf("store message: %v", err)
	}

	got, err := repo.GetMessageByIDAndDevice(deviceID, "msg-media-1")
	if err != nil {
		t.Fatalf("get message by id: %v", err)
	}
	if got == nil {
		t.Fatal("expected stored message")
	}
	if got.DirectPath != directPath {
		t.Fatalf("DirectPath = %q, want %q", got.DirectPath, directPath)
	}
}

func TestSQLiteRepositoryStoresBatchMessageDirectPath(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	now := time.Date(2026, time.June, 19, 8, 0, 0, 0, time.UTC)
	directPath := "/v/t62.7118-24/batch-media.enc?ccb=11-4"

	if err := repo.StoreChat(&domainChatStorage.Chat{
		DeviceID:        deviceID,
		JID:             chatJID,
		Name:            chatJID,
		LastMessageTime: now,
	}); err != nil {
		t.Fatalf("store chat: %v", err)
	}
	if err := repo.StoreMessagesBatch([]*domainChatStorage.Message{{
		ID:            "msg-media-batch-1",
		ChatJID:       chatJID,
		DeviceID:      deviceID,
		Sender:        "628999999999@s.whatsapp.net",
		Timestamp:     now,
		MediaType:     "video",
		URL:           "https://mmg.whatsapp.net/v/t62.7118-24/batch-media.enc?ccb=11-4",
		DirectPath:    directPath,
		MediaKey:      []byte("media-key"),
		FileSHA256:    []byte("file-sha"),
		FileEncSHA256: []byte("file-enc-sha"),
		FileLength:    5678,
	}}); err != nil {
		t.Fatalf("store messages batch: %v", err)
	}

	messages, err := repo.GetMessages(&domainChatStorage.MessageFilter{
		DeviceID: deviceID,
		ChatJID:  chatJID,
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("get messages: %v", err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected one message, got %d", len(messages))
	}
	if messages[0].DirectPath != directPath {
		t.Fatalf("DirectPath = %q, want %q", messages[0].DirectPath, directPath)
	}
}

func seedChatMessage(t *testing.T, repo *SQLiteRepository, deviceID, chatJID, messageID, content string, timestamp time.Time) {
	t.Helper()
	if err := repo.StoreChat(&domainChatStorage.Chat{
		DeviceID:        deviceID,
		JID:             chatJID,
		Name:            chatJID,
		LastMessageTime: timestamp,
	}); err != nil {
		t.Fatalf("store chat: %v", err)
	}
	if err := repo.StoreMessage(&domainChatStorage.Message{
		ID:        messageID,
		ChatJID:   chatJID,
		DeviceID:  deviceID,
		Sender:    "628999999999@s.whatsapp.net",
		Content:   content,
		Timestamp: timestamp,
	}); err != nil {
		t.Fatalf("store message: %v", err)
	}
}

func seedReaction(t *testing.T, repo *SQLiteRepository, deviceID, chatJID, messageID, reactorJID string) {
	t.Helper()
	if err := repo.StoreReaction(&domainChatStorage.Reaction{
		MessageID:  messageID,
		ChatJID:    chatJID,
		DeviceID:   deviceID,
		ReactorJID: reactorJID,
		Emoji:      "\U0001f44d",
		Timestamp:  time.Date(2026, time.May, 16, 8, 1, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("store reaction: %v", err)
	}
}

func getMessagesForTest(t *testing.T, repo *SQLiteRepository, deviceID, chatJID string) []*domainChatStorage.Message {
	t.Helper()
	messages, err := repo.GetMessages(&domainChatStorage.MessageFilter{
		DeviceID: deviceID,
		ChatJID:  chatJID,
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("get messages: %v", err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected one message, got %d", len(messages))
	}
	return messages
}

// TestSQLiteRepositoryGetOldestMessageByDevice pins the on-demand history sync
// anchor lookup: it must return the earliest message by timestamp for the
// given chat/device, ignoring newer messages and other devices' messages, and
// return (nil, nil) for a chat with nothing stored yet.
func TestGetNewestMessageAnchor(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	ctx := context.Background()
	const phone, lid = "62812@s.whatsapp.net", "98@lid"
	ts := time.Unix(1720000000, 0)
	rows := []*domainChatStorage.Message{
		{DeviceID: "a", ChatJID: phone, ID: "older", Content: "fixture", Timestamp: ts},
		{DeviceID: "a", ChatJID: lid, ID: "latest", Sender: phone, IsFromMe: true, Content: "fixture", Timestamp: ts.Add(time.Second)},
		{DeviceID: "a", ChatJID: phone, ID: "call:1", MediaType: "call", Content: "fixture", Timestamp: ts.Add(time.Hour)},
		{DeviceID: "b", ChatJID: lid, ID: "other-device", Content: "fixture", Timestamp: ts.Add(time.Hour)},
		{DeviceID: "a", ChatJID: "other@lid", ID: "other-chat", Content: "fixture", Timestamp: ts.Add(time.Hour)},
	}
	if err := repo.StoreMessagesBatch(rows); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetNewestMessageAnchor(ctx, "a", phone, lid)
	if err != nil || got == nil || got.ID != "latest" || got.Sender != phone || !got.IsFromMe || !got.Timestamp.Equal(ts.Add(time.Second)) {
		t.Fatalf("got %+v, err %v", got, err)
	}
	got, err = repo.GetNewestMessageAnchor(ctx, "c", phone, lid)
	if err != nil || got != nil {
		t.Fatalf("empty device history: %+v, %v", got, err)
	}
}

func TestSQLiteRepositoryGetOldestMessageByDevice(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	otherDeviceID := "device-b@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	base := time.Date(2026, time.June, 19, 8, 0, 0, 0, time.UTC)

	if err := repo.StoreChat(&domainChatStorage.Chat{
		DeviceID:        deviceID,
		JID:             chatJID,
		Name:            chatJID,
		LastMessageTime: base,
	}); err != nil {
		t.Fatalf("store chat: %v", err)
	}

	got, err := repo.GetOldestMessageByDevice(deviceID, chatJID)
	if err != nil {
		t.Fatalf("get oldest message (empty chat): %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil for chat with no stored messages, got %+v", got)
	}

	messages := []*domainChatStorage.Message{
		{ID: "msg-newest", ChatJID: chatJID, DeviceID: deviceID, Sender: "628999999999@s.whatsapp.net", Content: "newest", Timestamp: base.Add(2 * time.Hour)},
		{ID: "msg-oldest", ChatJID: chatJID, DeviceID: deviceID, Sender: "628999999999@s.whatsapp.net", Content: "oldest", Timestamp: base},
		{ID: "msg-middle", ChatJID: chatJID, DeviceID: deviceID, Sender: "628999999999@s.whatsapp.net", Content: "middle", Timestamp: base.Add(1 * time.Hour)},
		// Older timestamp but a different device — must not be selected.
		{ID: "msg-other-device", ChatJID: chatJID, DeviceID: otherDeviceID, Sender: "628999999999@s.whatsapp.net", Content: "other device", Timestamp: base.Add(-1 * time.Hour)},
	}
	if err := repo.StoreMessagesBatch(messages); err != nil {
		t.Fatalf("store messages batch: %v", err)
	}

	got, err = repo.GetOldestMessageByDevice(deviceID, chatJID)
	if err != nil {
		t.Fatalf("get oldest message: %v", err)
	}
	if got == nil {
		t.Fatal("expected the oldest stored message, got nil")
	}
	if got.ID != "msg-oldest" {
		t.Fatalf("oldest message ID = %q, want %q", got.ID, "msg-oldest")
	}
}

// TestSQLiteRepositoryGetOldestMessageByDeviceSkipsSyntheticCallRows pins the
// history-sync anchor fix: a synthetic call row (media_type "call", id
// "call:<callID>") stored by CreateIncomingCallRecord is not a real WhatsApp
// message the phone can recognize as a history-sync anchor, so it must never
// be selected over an older-but-real message.
func TestSQLiteRepositoryGetOldestMessageByDeviceSkipsSyntheticCallRows(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	base := time.Date(2026, time.June, 19, 8, 0, 0, 0, time.UTC)

	if err := repo.StoreChat(&domainChatStorage.Chat{
		DeviceID:        deviceID,
		JID:             chatJID,
		Name:            chatJID,
		LastMessageTime: base,
	}); err != nil {
		t.Fatalf("store chat: %v", err)
	}

	// Synthetic call row, older than the real message.
	if err := repo.StoreMessage(&domainChatStorage.Message{
		ID:        "call:call-1",
		ChatJID:   chatJID,
		DeviceID:  deviceID,
		Sender:    "628999999999@s.whatsapp.net",
		Content:   "Incoming call",
		Timestamp: base.Add(-1 * time.Hour),
		MediaType: "call",
	}); err != nil {
		t.Fatalf("store synthetic call row: %v", err)
	}

	if err := repo.StoreMessage(&domainChatStorage.Message{
		ID:        "msg-real",
		ChatJID:   chatJID,
		DeviceID:  deviceID,
		Sender:    "628999999999@s.whatsapp.net",
		Content:   "real message",
		Timestamp: base,
	}); err != nil {
		t.Fatalf("store real message: %v", err)
	}

	got, err := repo.GetOldestMessageByDevice(deviceID, chatJID)
	if err != nil {
		t.Fatalf("get oldest message: %v", err)
	}
	if got == nil {
		t.Fatal("expected the real message, got nil")
	}
	if got.ID != "msg-real" {
		t.Fatalf("oldest message ID = %q, want %q (synthetic call row must be excluded)", got.ID, "msg-real")
	}
}

func countMessageReactions(t *testing.T, repo *SQLiteRepository) int {
	t.Helper()
	var count int
	if err := repo.db.QueryRow(`SELECT COUNT(*) FROM message_reactions`).Scan(&count); err != nil {
		t.Fatalf("count message reactions: %v", err)
	}
	return count
}

func TestSQLiteRepositoryGetMessagesComparesTimeBoundsInUTC(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	at := func(hour, minute int) time.Time {
		return time.Date(2026, time.November, 18, hour, minute, 0, 0, time.UTC)
	}

	if err := repo.StoreChat(&domainChatStorage.Chat{DeviceID: deviceID, JID: chatJID, Name: chatJID, LastMessageTime: at(12, 0)}); err != nil {
		t.Fatalf("store chat: %v", err)
	}
	var stored []*domainChatStorage.Message
	for _, ts := range []time.Time{at(8, 59), at(9, 0), at(11, 30), at(11, 31)} {
		stored = append(stored, &domainChatStorage.Message{
			ID: ts.Format("1504"), ChatJID: chatJID, DeviceID: deviceID, Sender: chatJID, Content: "hi", Timestamp: ts,
		})
	}
	if err := repo.StoreMessagesBatch(stored); err != nil {
		t.Fatalf("store messages batch: %v", err)
	}

	// 10:00 and 12:30 in Paris are 09:00 and 11:30 UTC; the bounds are inclusive.
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatalf("load Europe/Paris: %v", err)
	}
	start, end := at(9, 0).In(paris), at(11, 30).In(paris)
	messages, err := repo.GetMessages(&domainChatStorage.MessageFilter{
		DeviceID: deviceID, ChatJID: chatJID, StartTime: &start, EndTime: &end, Limit: 10,
	})
	if err != nil {
		t.Fatalf("get messages: %v", err)
	}

	var got []string
	for _, message := range messages {
		got = append(got, message.ID)
	}
	if want := []string{"1130", "0900"}; !slices.Equal(got, want) {
		t.Fatalf("message IDs = %v, want %v", got, want)
	}
}

func TestMessageByIDSeeksThePrimaryKey(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	var id, parent, unused int
	var plan string
	if err := repo.bind("EXPLAIN QUERY PLAN "+repo.messageByIDSQL()).row(repo.db, "id", "device").Scan(&id, &parent, &unused, &plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "sqlite_autoindex_messages_1 (id=?)") {
		t.Fatalf("message lookup plan = %q, want a primary key seek", plan)
	}
}
