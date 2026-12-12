package chatstorage

import (
	"context"
	"database/sql"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestCreateMessageSkipsEmptyWithoutBumpingChatTime(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

	repo := NewStorageRepository(db).(*SQLiteRepository)
	if err := repo.InitializeSchema(); err != nil {
		t.Fatalf("init schema: %v", err)
	}

	oldTime := time.Date(2026, time.July, 24, 16, 31, 15, 0, time.UTC)
	chatJID := "5491100000011@s.whatsapp.net"
	if err := repo.StoreChat(&domainChatStorage.Chat{
		DeviceID:        "",
		JID:             chatJID,
		Name:            "Self",
		LastMessageTime: oldTime,
	}); err != nil {
		t.Fatalf("store chat: %v", err)
	}

	jid, _ := types.ParseJID(chatJID)
	emptyEvt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: jid, Sender: jid},
			ID:            "internal-1",
			Timestamp:     time.Date(2026, time.November, 29, 2, 5, 24, 0, time.UTC),
		},
		Message: &waE2E.Message{},
	}
	if err := repo.CreateMessage(context.Background(), emptyEvt); err != nil {
		t.Fatalf("CreateMessage empty: %v", err)
	}

	got, err := repo.GetChatByDevice("", chatJID)
	if err != nil || got == nil {
		t.Fatalf("GetChatByDevice: %v", err)
	}
	if !got.LastMessageTime.Equal(oldTime) {
		t.Fatalf("expected LastMessageTime %s to stay unchanged, got %s", oldTime, got.LastMessageTime)
	}

	olderTextEvt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: jid, Sender: jid},
			ID:            "older-1",
			Timestamp:     oldTime.Add(-time.Hour),
		},
		Message: &waE2E.Message{Conversation: proto.String("older text")},
	}
	if err := repo.CreateMessage(context.Background(), olderTextEvt); err != nil {
		t.Fatalf("CreateMessage older: %v", err)
	}
	got, err = repo.GetChatByDevice("", chatJID)
	if err != nil || got == nil {
		t.Fatalf("GetChatByDevice after older: %v", err)
	}
	if !got.LastMessageTime.Equal(oldTime) {
		t.Fatalf("expected LastMessageTime %s not to move backward, got %s", oldTime, got.LastMessageTime)
	}
}
