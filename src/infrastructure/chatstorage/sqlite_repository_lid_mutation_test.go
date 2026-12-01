package chatstorage

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type changingMessageMap struct {
	store.LIDStore
	phoneForLID func() (types.JID, error)
	lidForPhone func() (types.JID, error)
}

func (m *changingMessageMap) GetPNForLID(context.Context, types.JID) (types.JID, error) {
	return m.phoneForLID()
}

func (m *changingMessageMap) GetLIDForPN(context.Context, types.JID) (types.JID, error) {
	return m.lidForPhone()
}

func TestLIDTargetChangesDuringMutation(t *testing.T) {
	const id = "shared"
	owner := types.NewJID("15550100001", types.DefaultUserServer)
	lid := types.NewJID("990002", types.HiddenUserServer)
	phone := types.NewJID("15550100002", types.DefaultUserServer)
	otherChat := types.NewJID("15550100003", types.DefaultUserServer)
	for _, op := range []string{"delete for me", "edit", "revoke"} {
		t.Run(op, func(t *testing.T) {
			repo := newTestSQLiteRepository(t)
			seed := func(device string, chat types.JID) {
				require.NoError(t, repo.StoreMessage(&domain.Message{
					ID: id, DeviceID: device, ChatJID: chat.String(), Sender: chat.String(),
					Content: "before", Timestamp: time.Unix(1700000000, 0),
				}))
			}
			seed(owner.String(), lid)
			require.NoError(t, repo.StoreChat(&domain.Chat{DeviceID: owner.String(), JID: lid.String(), Name: "Initial name", LastMessageTime: time.Unix(1700000000, 0), Archived: true}))
			seed(owner.String(), otherChat)
			seed("other-device", lid)
			// Pause at the last unresolved lookup: the worker commits the move
			// before the caller receives the old result and tries to use it.
			moved := false
			lids := &changingMessageMap{phoneForLID: func() (types.JID, error) {
				if !moved {
					moved = true
					require.NoError(t, repo.ReconcileLIDChat(t.Context(), owner.String(), lid.String(), phone.String()))
					return types.EmptyJID, nil
				}
				return phone, nil
			}}
			client := &whatsmeow.Client{Store: &store.Device{ID: &owner, LIDs: lids}}
			ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("slot", client, repo))
			evt := &events.Message{Info: types.MessageInfo{
				ID: "mutation", Timestamp: time.Unix(1700000010, 0),
				MessageSource: types.MessageSource{Chat: lid, Sender: lid},
			}, Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Key: &waCommon.MessageKey{ID: proto.String(id)}}}}
			switch op {
			case "delete for me":
				removed, err := repo.DeleteMessageForMe(ctx, owner.String(), lid.String(), id)
				require.NoError(t, err)
				require.NotNil(t, removed)
				require.Equal(t, phone.String(), removed.ChatJID)
			case "edit":
				edited := &waE2E.Message{Conversation: proto.String("after")}
				require.NoError(t, repo.storeEditedMessage(ctx, evt, owner.String(), lid.String(), lid.String(), types.EmptyJID, edited, "Peer"))
			case "revoke":
				require.NoError(t, repo.revokeMessageByAuthor(ctx, owner.String(), lid.String(), lid.String(), types.EmptyJID, evt, id))
			}
			require.True(t, moved)
			got, err := repo.GetMessageByIDChatAndDevice(owner.String(), phone.String(), id)
			require.NoError(t, err)
			if op == "edit" {
				require.NotNil(t, got)
				require.Equal(t, "after", got.Content)
				chat, err := repo.GetChatByDevice(owner.String(), phone.String())
				require.NoError(t, err)
				require.NotNil(t, chat)
				require.True(t, chat.Archived)
				require.Equal(t, "Initial name", chat.Name)
				edits, err := repo.GetMessageEdits(id, owner.String())
				require.NoError(t, err)
				require.Len(t, edits, 1)
				require.Equal(t, phone.String(), edits[0].ChatJID)
			} else {
				require.Nil(t, got)
			}
			for device, chat := range map[string]types.JID{owner.String(): otherChat, "other-device": lid} {
				other, err := repo.GetMessageByIDChatAndDevice(device, chat.String(), id)
				require.NoError(t, err)
				require.NotNil(t, other)
				require.Equal(t, "before", other.Content)
			}
		})
	}
}

func TestTargetedMutationReportsLIDLookupError(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	owner := types.NewJID("15550100001", types.DefaultUserServer)
	lid := types.NewJID("990002", types.HiddenUserServer)
	phone := types.NewJID("15550100002", types.DefaultUserServer)
	const id = "history"
	require.NoError(t, repo.StoreMessage(&domain.Message{
		DeviceID: owner.String(), ChatJID: lid.String(), ID: id, Sender: lid.String(), Content: "original", Timestamp: time.Now(),
	}))
	fail := errors.New("mapping database unavailable")
	lids := &changingMessageMap{lidForPhone: func() (types.JID, error) { return types.EmptyJID, fail }}
	client := &whatsmeow.Client{Store: &store.Device{ID: &owner, LIDs: lids}}
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("slot", client, repo))
	evt := &events.Message{Info: types.MessageInfo{
		ID: "revoke", MessageSource: types.MessageSource{Chat: phone, Sender: phone},
	}, Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: &waCommon.MessageKey{ID: proto.String(id)},
	}}}
	require.ErrorIs(t, repo.CreateMessage(ctx, evt), fail)
	stored, err := repo.GetMessageByIDChatAndDevice(owner.String(), lid.String(), id)
	require.NoError(t, err)
	require.NotNil(t, stored)
	lids.lidForPhone = func() (types.JID, error) { return lid, nil }
	require.NoError(t, repo.CreateMessage(ctx, evt))
	for _, chat := range []types.JID{lid, phone} {
		stored, err := repo.GetMessageByIDChatAndDevice(owner.String(), chat.String(), id)
		require.NoError(t, err)
		require.Nil(t, stored)
	}
	_, err = repo.DeleteMessageForMe(ctx, "", phone.String(), id)
	require.Error(t, err)
}
