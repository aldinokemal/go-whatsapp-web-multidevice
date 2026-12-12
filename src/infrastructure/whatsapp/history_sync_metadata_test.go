package whatsapp

import (
	"context"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func TestProcessConversationMessagesRecentPreservesNewerTimestampAndArchive(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	newer := time.Date(2026, time.November, 13, 16, 5, 41, 0, time.UTC)
	older := uint64(time.Date(2026, time.November, 12, 22, 59, 28, 0, time.UTC).Unix())

	repo := &historyMessageBatchRepoSpy{
		existingChat: &domainChatStorage.Chat{
			DeviceID:            deviceID,
			JID:                 chatJID,
			LastMessageTime:     newer,
			Archived:            true,
			EphemeralExpiration: 86400,
		},
	}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, nil, nil))
	syncType := waHistorySync.HistorySync_RECENT
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{{
			ID: proto.String(chatJID),
			Messages: []*waHistorySync.HistorySyncMsg{{Message: &waWeb.WebMessageInfo{
				Key: &waCommon.MessageKey{
					RemoteJID: proto.String(chatJID),
					FromMe:    proto.Bool(false),
					ID:        proto.String("older-recent-msg"),
				},
				Message:          &waE2E.Message{Conversation: proto.String("older message")},
				MessageTimestamp: &older,
			}}},
		}},
	}

	if err := processConversationMessages(ctx, data, repo, nil); err != nil {
		t.Fatalf("processConversationMessages: %v", err)
	}
	if repo.lastStoredChat == nil {
		t.Fatal("expected chat to be stored")
	}
	if !repo.lastStoredChat.LastMessageTime.Equal(newer) {
		t.Fatalf("expected LastMessageTime %s, got %s", newer, repo.lastStoredChat.LastMessageTime)
	}
	if !repo.lastStoredChat.Archived {
		t.Fatal("expected Archived to remain true")
	}
	if repo.lastStoredChat.EphemeralExpiration != 86400 {
		t.Fatalf("expected EphemeralExpiration 86400, got %d", repo.lastStoredChat.EphemeralExpiration)
	}
}
