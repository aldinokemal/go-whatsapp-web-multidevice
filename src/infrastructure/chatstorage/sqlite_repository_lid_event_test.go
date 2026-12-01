package chatstorage

import (
	"path/filepath"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestMutationBeforeLIDReconciliation(t *testing.T) {
	account := types.NewJID("15550100101", types.DefaultUserServer)
	lid := types.NewJID("990001", types.HiddenUserServer)
	phone := types.NewJID("15550100001", types.DefaultUserServer)
	sessions, err := sqlstore.New(t.Context(), sqlite.DriverName, sqlite.FormatChatStorageURI("file:"+filepath.Join(t.TempDir(), "session.db"), false, true), nil)
	require.NoError(t, err)
	t.Cleanup(func() { sessions.Close() })
	device := sessions.NewDevice()
	device.ID, device.LIDs = &account, sessions.LIDMap
	require.NoError(t, device.LIDs.PutLIDMapping(t.Context(), lid, phone))

	for _, op := range []string{"live message", "partial live replay", "conflicting attachment", "repair failure", "peer edit", "peer revoke", "remove reaction", "direct reaction removal"} {
		t.Run(op, func(t *testing.T) {
			repo := newTestSQLiteRepository(t)
			ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("synthetic", &whatsmeow.Client{Store: device}, repo))
			const id = "history-1"
			when := time.Unix(1788249601, 0)
			require.NoError(t, repo.StoreMessage(&domain.Message{ID: id, DeviceID: account.String(), ChatJID: lid.String(), Sender: lid.String(), Content: "before", Timestamp: when}))
			evt := &events.Message{
				Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: phone, Sender: phone}, ID: "event-1", Timestamp: when.Add(time.Minute)},
				Message: &waE2E.Message{},
			}
			key := &waCommon.MessageKey{RemoteJID: proto.String(phone.String()), ID: proto.String(id)}
			switch op {
			case "partial live replay":
				require.NoError(t, repo.StoreMessage(&domain.Message{
					ID: id, DeviceID: account.String(), ChatJID: lid.String(), Sender: lid.String(), Content: "edited",
					MediaType: "image", Filename: "example.png", MediaKey: []byte{1, 2}, Timestamp: when,
				}))
				require.NoError(t, repo.StoreMessageEdit(&domain.MessageEdit{
					DeviceID: account.String(), ChatJID: lid.String(), OriginalMessageID: id, EditEventID: "edit",
					Editor: lid.String(), NewContent: "edited", EditedAt: when.Add(time.Minute),
				}))
				evt.Info.ID = id
				evt.Message.Conversation = proto.String("original")
				require.NoError(t, repo.CreateMessage(ctx, evt))
				got, err := repo.GetMessageByIDChatAndDevice(account.String(), phone.String(), id)
				require.NoError(t, err)
				require.NotNil(t, got)
				require.Equal(t, "edited", got.Content)
				require.Equal(t, "image", got.MediaType)
				require.Equal(t, "example.png", got.Filename)
				require.Equal(t, []byte{1, 2}, got.MediaKey)
				return
			case "conflicting attachment":
				require.NoError(t, repo.StoreMessage(&domain.Message{
					ID: id, DeviceID: account.String(), ChatJID: lid.String(), Sender: lid.String(), Content: "first",
					MediaType: "image", MediaKey: []byte{1, 2}, Timestamp: when,
				}))
				evt.Info.ID = id
				evt.Message.ImageMessage = &waE2E.ImageMessage{Caption: proto.String("other"), MediaKey: []byte{9, 8}}
				require.Error(t, repo.CreateMessage(ctx, evt))
				got, err := repo.GetMessageByIDChatAndDevice(account.String(), phone.String(), id)
				require.NoError(t, err)
				require.NotNil(t, got)
				require.Equal(t, "first", got.Content)
				require.Equal(t, []byte{1, 2}, got.MediaKey)
				return
			case "repair failure":
				_, err := repo.db.Exec(`CREATE TRIGGER fail_move BEFORE UPDATE OF chat_jid ON messages
					BEGIN SELECT RAISE(ABORT, 'injected write failure'); END`)
				require.NoError(t, err)
				evt.Message.Conversation = proto.String("live")
				require.NoError(t, repo.CreateMessage(ctx, evt))
				live, err := repo.GetMessageByIDChatAndDevice(account.String(), phone.String(), evt.Info.ID)
				require.NoError(t, err)
				require.NotNil(t, live)
				evt.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: key}}
				require.Error(t, repo.CreateMessage(ctx, evt))
				source, err := repo.GetMessageByIDChatAndDevice(account.String(), lid.String(), id)
				require.NoError(t, err)
				require.NotNil(t, source)
				return
			case "live message":
				evt.Info.Timestamp = when.Add(-time.Minute) // delayed live delivery predates the imported history
				evt.Message.Conversation = proto.String("live")
				require.NoError(t, repo.CreateMessage(ctx, evt))
				history, err := repo.GetMessageByIDChatAndDevice(account.String(), phone.String(), id)
				require.NoError(t, err)
				require.NotNil(t, history, "history must already be visible before the periodic sweep")
				chat, err := repo.GetChatByDevice(account.String(), phone.String())
				require.NoError(t, err)
				require.NotNil(t, chat)
				require.True(t, chat.LastMessageTime.Equal(when), "late delivery must retain the latest history timestamp")
				return
			case "peer edit":
				evt.Message.ProtocolMessage = &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: key, EditedMessage: &waE2E.Message{Conversation: proto.String("after")}}
				require.NoError(t, repo.CreateMessage(ctx, evt))
			case "peer revoke":
				evt.Message.ProtocolMessage = &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: key}
				require.NoError(t, repo.CreateMessage(ctx, evt))
			case "remove reaction", "direct reaction removal":
				require.NoError(t, repo.StoreReaction(&domain.Reaction{DeviceID: account.String(), ChatJID: lid.String(), ReactorJID: lid.String(), MessageID: id, Emoji: "👍", Timestamp: when}))
				evt.Message.ReactionMessage = &waE2E.ReactionMessage{Key: key, Text: proto.String("")}
				if op == "remove reaction" {
					previous, err := repo.GetReactionForEvent(ctx, evt)
					require.NoError(t, err)
					require.NotNil(t, previous)
					require.Equal(t, "👍", previous.Emoji)
				}
				require.NoError(t, repo.CreateReaction(ctx, evt))
			}

			require.NoError(t, repo.ReconcileLIDChat(ctx, account.String(), lid.String(), phone.String()))
			messages, err := repo.GetMessages(&domain.MessageFilter{DeviceID: account.String(), ChatJID: phone.String()})
			require.NoError(t, err)
			if op == "peer revoke" {
				require.Empty(t, messages)
				return
			}
			require.Len(t, messages, 1)
			if op == "peer edit" {
				require.Equal(t, "after", messages[0].Content)
			} else {
				require.Empty(t, messages[0].Reactions)
			}
		})
	}
}

func TestDirectChatMutationsUseStoredPeerAddress(t *testing.T) {
	account := types.NewJID("15550100101", types.DefaultUserServer)
	lid := types.NewJID("990001", types.HiddenUserServer)
	phone := types.NewJID("15550100001", types.DefaultUserServer)
	ownLID := types.NewJID("990099", types.HiddenUserServer)
	peerAD := types.NewADJID(lid.User, types.LIDDomain, 7)
	phoneAD := types.NewADJID(phone.User, types.WhatsAppDomain, 7)
	sessions, err := sqlstore.New(t.Context(), sqlite.DriverName, sqlite.FormatChatStorageURI("file:"+filepath.Join(t.TempDir(), "peer-map.db"), false, true), nil)
	require.NoError(t, err)
	t.Cleanup(func() { sessions.Close() })
	device := sessions.NewDevice()
	device.ID, device.LIDs = &account, sessions.LIDMap
	require.NoError(t, device.LIDs.PutLIDMapping(t.Context(), lid, phone))
	for _, tc := range []struct {
		name   string
		source types.MessageSource
	}{
		{"incoming by phone", types.MessageSource{Chat: phone, Sender: phoneAD, SenderAlt: peerAD}},
		{"incoming by LID", types.MessageSource{Chat: lid, Sender: peerAD, SenderAlt: phoneAD}},
		{"outgoing by LID", types.MessageSource{Chat: peerAD, Sender: account, IsFromMe: true, SenderAlt: ownLID, RecipientAlt: phoneAD}},
		{"outgoing by phone", types.MessageSource{Chat: phone, Sender: account, IsFromMe: true, SenderAlt: ownLID, RecipientAlt: peerAD}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newTestSQLiteRepository(t)
			ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("slot", &whatsmeow.Client{Store: device}, repo))
			author := lid
			if tc.source.IsFromMe {
				author = account
			}
			for _, chat := range []types.JID{lid, ownLID} {
				require.NoError(t, repo.StoreMessage(&domain.Message{DeviceID: account.String(), ChatJID: chat.String(), ID: "first", Sender: author.String(), Content: "before", IsFromMe: tc.source.IsFromMe, Timestamp: time.Unix(1770000000, 0)}))
			}
			evt := &events.Message{
				Info: types.MessageInfo{MessageSource: tc.source, ID: "edit-1", Timestamp: time.Unix(1770000060, 0)},
				Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
					Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("first")},
					EditedMessage: &waE2E.Message{Conversation: proto.String("after")},
				}},
			}
			require.NoError(t, repo.CreateMessage(ctx, evt))
			got, err := repo.GetMessageByIDChatAndDevice(account.String(), phone.String(), "first")
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, "after", got.Content)
			old, err := repo.GetMessageByIDChatAndDevice(account.String(), lid.String(), "first")
			require.NoError(t, err)
			require.Nil(t, old)
			unrelated, err := repo.GetMessageByIDChatAndDevice(account.String(), ownLID.String(), "first")
			require.NoError(t, err)
			require.NotNil(t, unrelated)
			require.Equal(t, "before", unrelated.Content)
		})
	}
}

func TestDirectChatWaitsForStoredMapping(t *testing.T) {
	ctx := t.Context()
	account := types.NewJID("15550100101", types.DefaultUserServer)
	phone := types.NewJID("15550100001", types.DefaultUserServer)
	lid := types.NewJID("990001", types.HiddenUserServer)
	sessions, err := sqlstore.New(ctx, sqlite.DriverName, sqlite.FormatChatStorageURI("file:"+filepath.Join(t.TempDir(), "account.db"), false, true), nil)
	require.NoError(t, err)
	t.Cleanup(func() { sessions.Close() })
	accountStore := sessions.NewDevice()
	accountStore.ID, accountStore.LIDs = &account, sessions.LIDMap
	repo := newTestSQLiteRepository(t)
	ctx = whatsapp.ContextWithDevice(ctx, whatsapp.NewDeviceInstance("slot", &whatsmeow.Client{Store: accountStore}, repo))
	when := time.Unix(1770000000, 0)
	require.NoError(t, repo.StoreMessage(&domain.Message{DeviceID: account.String(), ChatJID: lid.String(), Sender: lid.String(), ID: "history", Content: "history", Timestamp: when}))

	evt := &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: phone, Sender: phone, SenderAlt: lid}, ID: "live", Timestamp: when.Add(time.Minute)},
		Message: &waE2E.Message{Conversation: proto.String("live")},
	}
	require.NoError(t, repo.CreateMessage(ctx, evt))
	stored, err := repo.GetMessageByIDChatAndDevice(account.String(), lid.String(), "history")
	require.NoError(t, err)
	require.NotNil(t, stored, "the history keeps its original address until the account map is available")
	require.NoError(t, accountStore.LIDs.PutLIDMapping(ctx, lid, phone))
	require.NoError(t, repo.CreateMessage(ctx, evt))
	messages, err := repo.GetMessages(&domain.MessageFilter{DeviceID: account.String(), ChatJID: phone.String()})
	require.NoError(t, err)
	require.Len(t, messages, 2)
}
