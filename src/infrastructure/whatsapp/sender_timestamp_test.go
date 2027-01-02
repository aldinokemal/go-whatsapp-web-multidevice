package whatsapp

import (
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func TestLiveEditsBoundSenderClock(t *testing.T) {
	peer := types.NewJID("15550101140", types.DefaultUserServer)
	const year = 365 * 24 * time.Hour
	for _, tc := range []struct {
		name          string
		first, second time.Duration
	}{
		{"correct", 0, 0},
		{"fast", 90 * time.Second, 0},
		{"future", 10 * year, 0},
		{"past", 0, -5 * year},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := eventTestStore(t).(*chatstorage.SQLRepository)
			client, ctx := historyNameTestDevice(t, peer, types.ContactInfo{})
			sent := time.Unix(1788249600, 0)
			original := textEventForTest("original", peer)
			original.Info.Sender, original.Info.Timestamp = peer, sent
			require.NoError(t, StoreMessageEvent(ctx, repo, original))
			deliver := func(id string, at time.Time, skew time.Duration) {
				t.Helper()
				raw := client.BuildEdit(peer, original.Info.ID, &waE2E.Message{Conversation: proto.String(id)})
				raw.GetEditedMessage().GetMessage().ProtocolMessage.TimestampMS = proto.Int64(at.Add(skew).UnixMilli())
				evt := (&events.Message{Info: original.Info, RawMessage: raw}).UnwrapRaw()
				evt.Info.ID, evt.Info.Timestamp = id, at
				require.NoError(t, StoreMessageEvent(ctx, repo, evt))
			}
			deliver("v1", sent.Add(10*time.Second), tc.first)
			deliver("v2", sent.Add(time.Minute), tc.second)
			device := StorageDeviceID(ctx, client)
			row, err := repo.GetMessageByIDChatAndDevice(device, peer.String(), original.Info.ID)
			require.NoError(t, err)
			require.NotNil(t, row)
			require.Equal(t, "v2", row.Content)
			edits, err := repo.GetMessageEdits(original.Info.ID, device)
			require.NoError(t, err)
			require.Len(t, edits, 2)
			require.Equal(t, "v2", edits[1].NewContent)
			require.True(t, edits[1].EditedAt.Equal(sent.Add(time.Minute)))
		})
	}
}

func TestHistoryEditsBoundSenderClock(t *testing.T) {
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	peer := types.NewJID("15550101140", types.DefaultUserServer)
	client, ctx := historyNameTestDevice(t, peer, types.ContactInfo{})
	repo := eventTestStore(t).(*chatstorage.SQLRepository)
	const id = "original"
	sent := time.Unix(1788249600, 0)
	importEdit := func(eventID string, at, senderTime time.Time) {
		raw := client.BuildEdit(peer, id, &waE2E.Message{Conversation: proto.String(eventID)})
		raw.GetEditedMessage().GetMessage().ProtocolMessage.TimestampMS = proto.Int64(senderTime.UnixMilli())
		data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, peer.String(), raw)
		msg := data.Conversations[0].Messages[0].Message
		msg.Key.ID, msg.MessageTimestamp = proto.String(eventID), proto.Uint64(uint64(at.Unix()))
		require.NoError(t, processHistorySync(ctx, data, repo, client))
	}
	importEdit(id, sent, sent.Add(whatsmeow.EditWindow+time.Minute))
	importEdit("event", sent.Add(time.Minute), sent.Add(90*time.Second))
	edits, err := repo.GetMessageEdits(id, StorageDeviceID(ctx, client))
	require.NoError(t, err)
	require.Len(t, edits, 2)
	require.True(t, edits[0].EditedAt.Equal(sent))
	require.True(t, edits[1].EditedAt.Equal(sent.Add(time.Minute)))
}

func TestReactionRemovalAfterFastSenderClock(t *testing.T) {
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	for _, source := range []string{"live", "history"} {
		t.Run(source, func(t *testing.T) {
			repo := eventTestStore(t)
			add := reactionEventForTest("event", "original", "👍")
			peer := add.Info.Chat
			client, ctx := historyNameTestDevice(t, peer, types.ContactInfo{})
			at := time.Unix(1788249600, 0)
			add.Info.Sender, add.Info.Timestamp = peer, at
			add.Message.ReactionMessage.SenderTimestampMS = proto.Int64(at.Add(90 * time.Second).UnixMilli())
			if source == "history" {
				data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, peer.String(), add.Message)
				data.Conversations[0].Messages[0].Message.MessageTimestamp = proto.Uint64(uint64(at.Unix()))
				require.NoError(t, processHistorySync(ctx, data, repo, client))
			} else {
				reaction, err := reactionFromEvent(ctx, add)
				require.NoError(t, err)
				require.NoError(t, repo.StoreReaction(reaction))
			}
			remove := reactionEventForTest("remove", "original", "")
			remove.Info.Sender, remove.Info.Timestamp = peer, at.Add(50*time.Second)
			target, err := reactionFromEvent(ctx, remove)
			require.NoError(t, err)
			stored, err := repo.GetReaction(ctx, target)
			require.NoError(t, err)
			require.NotNil(t, stored)
			require.NoError(t, repo.StoreReaction(target))
			stored, err = repo.GetReaction(ctx, target)
			require.NoError(t, err)
			require.Nil(t, stored)
		})
	}
}
