package whatsapp

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/pgtest"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func TestReactionAfterChatLIDResolved(t *testing.T) {
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var repo domain.IChatStorageRepository
			if backend == "postgres" {
				db, _ := pgtest.Open(t)
				repo = chatstorage.NewStorageRepository(db)
				require.NoError(t, repo.InitializeSchema())
			} else {
				repo = eventTestStore(t)
			}
			phone := types.NewJID("15551230001", types.DefaultUserServer)
			lid := types.NewJID("123456", types.HiddenUserServer)
			client, ctx := historyNameTestDevice(t, phone, types.ContactInfo{})
			client.Store.LIDs = &chatDisplayNameLIDStore{}
			evt := reactionEventForTest("original", "target", "first")
			evt.Info.Chat, evt.Info.Sender, evt.Info.IsFromMe = lid, client.Store.GetJID(), true
			first, err := reactionFromEvent(ctx, evt)
			require.NoError(t, err)
			require.Equal(t, lid.String(), first.ChatJID)
			// The only copy of this target is still in the original LID chat.
			require.NoError(t, repo.StoreMessage(&domain.Message{
				ID: first.MessageID, DeviceID: first.DeviceID, ChatJID: first.ChatJID,
				Sender: first.ReactorJID, Content: "hello", Timestamp: first.Timestamp,
			}))
			require.NoError(t, repo.StoreReaction(first))

			// A phone JID alone cannot identify an earlier LID reaction.
			evt.Info.Chat = phone
			evt.Info.Timestamp = evt.Info.Timestamp.Add(2 * time.Second)
			evt.Message.ReactionMessage.Text = proto.String("")
			unmapped, err := reactionFromEvent(ctx, evt)
			require.NoError(t, err)
			require.NoError(t, repo.StoreReaction(unmapped))
			saved, err := repo.GetReaction(ctx, first)
			require.NoError(t, err)
			require.NotNil(t, saved)

			client.Store.LIDs = &chatDisplayNameLIDStore{lid: lid, pn: phone}
			change := reactionEventForTest("replacement", "target", "second")
			data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, phone.String(), change.Message)
			msg := data.Conversations[0].Messages[0].Message
			msg.Key.FromMe = proto.Bool(true)
			msg.MessageTimestamp = proto.Uint64(uint64(first.Timestamp.Unix() + 1))
			require.NoError(t, processHistorySync(ctx, data, repo, client))
			saved, err = repo.GetReaction(ctx, first)
			require.NoError(t, err)
			require.NotNil(t, saved)
			require.Equal(t, "second", saved.Emoji)

			// The phone copy can arrive with an older reaction. Only its
			// chat association should change, not the current emoji or time.
			target := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, phone.String(),
				&waE2E.Message{Conversation: proto.String("hello")}).Conversations[0].Messages[0]
			target.Message.Key.ID = proto.String(first.MessageID)
			data.Conversations[0].Messages = append(data.Conversations[0].Messages, target)
			msg.MessageTimestamp = proto.Uint64(uint64(first.Timestamp.Unix()))
			msg.Message.ReactionMessage.Text = proto.String("older")
			require.NoError(t, processHistorySync(ctx, data, repo, client))
			filter := &domain.MessageFilter{DeviceID: first.DeviceID, ChatJID: phone.String(), Limit: 10}
			rows, err := repo.GetMessages(filter)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Len(t, rows[0].Reactions, 1)
			require.Equal(t, "second", rows[0].Reactions[0].Emoji)
			require.True(t, rows[0].Reactions[0].Timestamp.Equal(saved.Timestamp))
			// The LID copy of the target reads the same reaction through its alias.
			rows, err = newDeviceChatStorage(first.DeviceID, repo).GetMessages(
				&domain.MessageFilter{ChatJID: lid.String(), ChatAlias: phone.String(), Limit: 10})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Len(t, rows[0].Reactions, 1)
			require.Equal(t, "second", rows[0].Reactions[0].Emoji)

			msg.MessageTimestamp = proto.Uint64(uint64(evt.Info.Timestamp.Unix()))
			msg.Message.ReactionMessage.Text = proto.String("third")
			require.NoError(t, processHistorySync(ctx, data, repo, client))
			rows, err = repo.GetMessages(filter)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Len(t, rows[0].Reactions, 1)
			require.Equal(t, "third", rows[0].Reactions[0].Emoji)

			remove, err := reactionFromEvent(ctx, evt)
			require.NoError(t, err)
			removed, err := repo.RemoveReaction(ctx, remove)
			require.NoError(t, err)
			require.Equal(t, "third", removed)
			saved, err = repo.GetReaction(ctx, remove)
			require.NoError(t, err)
			require.Nil(t, saved)
		})
	}
}
