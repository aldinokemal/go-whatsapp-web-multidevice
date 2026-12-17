package usecase

import (
	"context"
	"database/sql"
	"testing"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

const labelAccount = "628999999999@s.whatsapp.net"

func labelTestService(t *testing.T) (context.Context, serviceChat, domainChatStorage.IChatStorageRepository) {
	t.Helper()
	db, err := sql.Open(sqlite.DriverName, ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	repo := chatstorage.NewStorageRepository(db)
	require.NoError(t, repo.InitializeSchema())
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(labelAccount, nil, nil))
	return ctx, serviceChat{chatStorageRepo: repo}, repo
}

func TestWriteLabel(t *testing.T) {
	custom := &waSyncAction.LabelEditAction{
		Name: proto.String("Lead"), Color: proto.Int32(1), OrderIndex: proto.Int32(7),
		IsActive: proto.Bool(true), Type: waSyncAction.LabelEditAction_CUSTOM.Enum(),
	}
	current := map[string]*waSyncAction.LabelEditAction{
		"1":   custom,
		"12":  {Name: proto.String("Gone"), Deleted: proto.Bool(true)},
		"abc": {Name: proto.String("Odd ID")},
	}
	read := func(context.Context) (map[string]*waSyncAction.LabelEditAction, error) { return current, nil }
	var sent []appstate.PatchInfo
	send := func(_ context.Context, patch appstate.PatchInfo) error {
		sent = append(sent, patch)
		return nil
	}
	sentAction := func() *waSyncAction.LabelEditAction {
		require.NotEmpty(t, sent)
		patch := sent[len(sent)-1]
		require.Equal(t, appstate.WAPatchRegular, patch.Type)
		require.Len(t, patch.Mutations, 1)
		return patch.Mutations[0].Value.GetLabelEditAction()
	}

	t.Run("create numbers after deleted labels", func(t *testing.T) {
		ctx, service, repo := labelTestService(t)
		sent = nil
		name, color := "VIP", 4
		label, err := service.writeLabel(ctx, read, send, "", &name, &color, false)
		require.NoError(t, err)
		assert.Equal(t, "13", label.ID)
		assert.Equal(t, []string{appstate.IndexLabelEdit, "13"}, sent[0].Mutations[0].Index)
		assert.True(t, proto.Equal(&waSyncAction.LabelEditAction{Name: proto.String("VIP"), Color: proto.Int32(4), Deleted: proto.Bool(false)}, sentAction()))
		stored, err := repo.ListLabels(labelAccount)
		require.NoError(t, err)
		assert.Equal(t, []domainChatStorage.Label{{ID: "13", Name: "VIP", Color: 4, Type: "NONE"}}, stored)
	})

	t.Run("rename keeps the other fields", func(t *testing.T) {
		ctx, service, repo := labelTestService(t)
		sent = nil
		name := "Hot lead"
		label, err := service.writeLabel(ctx, read, send, "1", &name, nil, false)
		require.NoError(t, err)
		assert.Equal(t, "CUSTOM", label.Type)
		want := proto.Clone(custom).(*waSyncAction.LabelEditAction)
		want.Name, want.Deleted = proto.String("Hot lead"), proto.Bool(false)
		assert.True(t, proto.Equal(want, sentAction()), "got %v", sentAction())
		assert.Equal(t, "Lead", custom.GetName(), "the read copy is not modified")
		stored, err := repo.ListLabels(labelAccount)
		require.NoError(t, err)
		assert.Equal(t, []domainChatStorage.Label{{ID: "1", Name: "Hot lead", Color: 1, Type: "CUSTOM"}}, stored)
	})

	t.Run("delete removes the label and its chats", func(t *testing.T) {
		ctx, service, repo := labelTestService(t)
		require.NoError(t, repo.ReplaceLabels(labelAccount, []domainChatStorage.Label{{ID: "1", Name: "Lead"}}, []domainChatStorage.ChatLabel{{ChatJID: "628111@s.whatsapp.net", LabelID: "1"}}))
		sent = nil
		_, err := service.writeLabel(ctx, read, send, "1", nil, nil, true)
		require.NoError(t, err)
		assert.True(t, sentAction().GetDeleted())
		assert.Equal(t, "Lead", sentAction().GetName())
		stored, err := repo.ListLabels(labelAccount)
		require.NoError(t, err)
		assert.Empty(t, stored)
		chats, err := repo.ListChatLabels(labelAccount, []string{"628111@s.whatsapp.net"})
		require.NoError(t, err)
		assert.Empty(t, chats)
	})

	for _, id := range []string{"12", "404"} {
		t.Run("unknown or deleted label "+id, func(t *testing.T) {
			ctx, service, _ := labelTestService(t)
			sent = nil
			name := "x"
			_, err := service.writeLabel(ctx, read, send, id, &name, nil, false)
			assert.ErrorIs(t, err, pkgError.ErrLabelNotFound)
			assert.Empty(t, sent)
		})
	}
}

func TestSendLabelChat(t *testing.T) {
	chat := types.NewJID("628123456789", types.DefaultUserServer)
	lid := types.NewJID("123456789", types.HiddenUserServer)
	lids := lidStoreStub{lid: lid}
	var sent []appstate.PatchInfo
	send := func(_ context.Context, patch appstate.PatchInfo) error {
		sent = append(sent, patch)
		return nil
	}
	targets := func(patch appstate.PatchInfo) []string {
		var jids []string
		for _, mutation := range patch.Mutations {
			jids = append(jids, mutation.Index[2])
		}
		return jids
	}
	ctx, service, repo := labelTestService(t)

	err := service.sendLabelChat(ctx, lids, send, chat, "1", true)
	assert.ErrorIs(t, err, pkgError.ErrLabelNotFound)
	assert.Empty(t, sent, "an unknown label sends nothing")

	require.NoError(t, repo.UpsertLabel(labelAccount, domainChatStorage.Label{ID: "1", Name: "Lead"}))
	require.NoError(t, service.sendLabelChat(ctx, lids, send, chat, "1", true))
	require.Len(t, sent, 1)
	assert.Equal(t, []string{chat.String()}, targets(sent[0]))
	chats, err := repo.ListChatLabels(labelAccount, []string{chat.String()})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{chat.String(): {"1"}}, chats)

	require.NoError(t, service.sendLabelChat(ctx, lids, send, chat, "1", false))
	require.Len(t, sent, 2)
	assert.Equal(t, []string{chat.String(), lid.String()}, targets(sent[1]), "removal clears the LID spelling too")
	for _, mutation := range sent[1].Mutations {
		assert.False(t, mutation.Value.GetLabelAssociationAction().GetLabeled())
	}
	chats, err = repo.ListChatLabels(labelAccount, []string{chat.String()})
	require.NoError(t, err)
	assert.Empty(t, chats)
}

func TestListChatsShowsAndFiltersLabels(t *testing.T) {
	ctx, service, repo := labelTestService(t)
	for _, jid := range []string{"628111@s.whatsapp.net", "628222@s.whatsapp.net"} {
		require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: labelAccount, JID: jid, Name: jid}))
	}
	require.NoError(t, repo.SetChatLabel(labelAccount, "628111@s.whatsapp.net", "2", true))
	require.NoError(t, repo.SetChatLabel(labelAccount, "628111@s.whatsapp.net", "10", true))

	all, err := service.ListChats(ctx, domainChat.ListChatsRequest{})
	require.NoError(t, err)
	labels := map[string][]string{}
	for _, chat := range all.Data {
		labels[chat.JID] = chat.Labels
	}
	assert.Equal(t, map[string][]string{"628111@s.whatsapp.net": {"2", "10"}, "628222@s.whatsapp.net": nil}, labels)

	filtered, err := service.ListChats(ctx, domainChat.ListChatsRequest{LabelID: "10"})
	require.NoError(t, err)
	require.Len(t, filtered.Data, 1)
	assert.Equal(t, "628111@s.whatsapp.net", filtered.Data[0].JID)
	assert.Equal(t, 1, filtered.Pagination.Total)
}
