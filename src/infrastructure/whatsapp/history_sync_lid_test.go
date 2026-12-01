package whatsapp

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestHistorySyncUsesOwningDevicesLIDMap(t *testing.T) {
	quietLog(t)
	owner := mentionClient()
	other := mentionClient()
	otherAccount := types.NewADJID("15550000002", 0, 3)
	other.Store.ID = &otherAccount
	other.Store.LIDs = &mentionLIDStore{phoneNumbers: map[types.JID]types.JID{
		mentionLID: types.NewJID("15550000003", types.DefaultUserServer),
	}}
	companionLID := mentionLID
	companionLID.Device = 7
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance("slot-a", owner, nil))

	t.Run("push name", func(t *testing.T) {
		repo := &historyMessageBatchRepoSpy{}
		data := &waHistorySync.HistorySync{
			SyncType:  waHistorySync.HistorySync_PUSH_NAME.Enum(),
			Pushnames: []*waHistorySync.Pushname{{ID: proto.String(companionLID.String()), Pushname: proto.String("Peer")}},
		}
		require.NoError(t, processHistorySync(ctx, data, repo, other))
		require.NotNil(t, repo.lastStoredChat)
		require.Equal(t, mentionPhone.String(), repo.lastStoredChat.JID)
		require.Equal(t, mentionAccount.String(), repo.lastStoredChat.DeviceID)
	})

	for _, syncType := range []waHistorySync.HistorySync_HistorySyncType{waHistorySync.HistorySync_RECENT, waHistorySync.HistorySync_FULL} {
		t.Run(syncType.String(), func(t *testing.T) {
			repo := &historyMessageBatchRepoSpy{existingChat: &domain.Chat{
				DeviceID: mentionAccount.String(), JID: mentionPhone.String(), Archived: true,
				EphemeralExpiration: 900, LastMessageTime: time.Unix(1788250600, 0),
			}}
			data := historySyncWithContextMessage(syncType, companionLID.String(), &waE2E.Message{Conversation: proto.String("from me")})
			data.Conversations[0].Messages[0].Message.Key.FromMe = proto.Bool(true)
			data.Conversations[0].EphemeralExpiration = proto.Uint32(60)
			require.NoError(t, processHistorySync(ctx, data, repo, other))
			require.Len(t, repo.lastBatch, 1)
			msg := repo.lastBatch[0]
			require.Equal(t, mentionPhone.String(), msg.ChatJID)
			require.Equal(t, mentionAccount.String(), msg.DeviceID)
			require.Equal(t, mentionAccount.String(), msg.Sender)
			if syncType == waHistorySync.HistorySync_FULL {
				require.Nil(t, repo.lastStoredChat, "an older FULL page must leave current chat metadata intact")
			}
		})
	}
}
