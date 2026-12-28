package usecase

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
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
		"5":   {Name: proto.String("Unread"), IsImmutable: proto.Bool(true), Type: waSyncAction.LabelEditAction_UNREAD.Enum()},
		"6":   {Name: proto.String("Groups"), Type: waSyncAction.LabelEditAction_GROUPS.Enum()},
		"7":   {Name: proto.String("Fixed"), IsImmutable: proto.Bool(true), Type: waSyncAction.LabelEditAction_CUSTOM.Enum()},
	}
	// storedLabels saves WhatsApp's current labels as a sync would.
	storedLabels := func(t *testing.T, repo domainChatStorage.LabelStore) {
		t.Helper()
		var rows []domainChatStorage.Label
		for id, action := range current {
			row, err := whatsapp.LabelRecord(id, action, 0)
			require.NoError(t, err)
			rows = append(rows, row)
		}
		require.NoError(t, repo.ReplaceLabels(labelAccount, rows, []domainChatStorage.ChatLabel{{ChatJID: "628111@s.whatsapp.net", LabelID: "1"}}))
	}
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
	visible := func(t *testing.T, repo domainChatStorage.LabelStore, id string) *domainChatStorage.Label {
		t.Helper()
		labels, err := repo.ListLabels(labelAccount)
		require.NoError(t, err)
		for _, label := range labels {
			if label.ID == id {
				// The row carries the sent patch's time, so its own delayed event cannot replace a later edit.
				assert.Equal(t, sent[len(sent)-1].Timestamp.UnixMilli(), label.UpdatedAt)
				label.Action, label.UpdatedAt = nil, 0
				return &label
			}
		}
		return nil
	}

	t.Run("create numbers after tombstones", func(t *testing.T) {
		ctx, service, repo := labelTestService(t)
		storedLabels(t, repo)
		sent = nil
		name, color := "VIP", 4
		label, err := service.writeLabel(ctx, send, "", &name, &color, false)
		require.NoError(t, err)
		assert.Equal(t, "13", label.ID)
		assert.Equal(t, []string{appstate.IndexLabelEdit, "13"}, sent[0].Mutations[0].Index)
		assert.True(t, proto.Equal(&waSyncAction.LabelEditAction{Name: proto.String("VIP"), Color: proto.Int32(4), Deleted: proto.Bool(false)}, sentAction()))
		assert.Equal(t, &domainChatStorage.Label{ID: "13", Name: "VIP", Color: 4, Type: "NONE"}, visible(t, repo, "13"))
	})

	t.Run("rename keeps the other fields", func(t *testing.T) {
		ctx, service, repo := labelTestService(t)
		storedLabels(t, repo)
		sent = nil
		name := "Hot lead"
		label, err := service.writeLabel(ctx, send, "1", &name, nil, false)
		require.NoError(t, err)
		assert.Equal(t, "CUSTOM", label.Type)
		want := proto.Clone(custom).(*waSyncAction.LabelEditAction)
		want.Name, want.Deleted = proto.String("Hot lead"), proto.Bool(false)
		assert.True(t, proto.Equal(want, sentAction()), "got %v", sentAction())
		assert.Equal(t, &domainChatStorage.Label{ID: "1", Name: "Hot lead", Color: 1, Type: "CUSTOM"}, visible(t, repo, "1"))
	})

	t.Run("delete leaves a tombstone without chats", func(t *testing.T) {
		ctx, service, repo := labelTestService(t)
		storedLabels(t, repo)
		sent = nil
		_, err := service.writeLabel(ctx, send, "1", nil, nil, true)
		require.NoError(t, err)
		assert.True(t, sentAction().GetDeleted())
		assert.Equal(t, "Lead", sentAction().GetName())
		assert.True(t, visible(t, repo, "1").Deleted)
		chats, err := repo.ListChatLabels(labelAccount, []string{"628111@s.whatsapp.net"})
		require.NoError(t, err)
		assert.Empty(t, chats)
		page, err := service.ListLabels(ctx, pagination.Request{})
		require.NoError(t, err)
		for _, label := range page.Data {
			assert.NotContains(t, []string{"1", "12"}, label.ID, "tombstones stay out of the list")
		}
	})

	for _, id := range []string{"5", "6", "7"} {
		t.Run("built-in or immutable label "+id+" cannot change", func(t *testing.T) {
			ctx, service, repo := labelTestService(t)
			storedLabels(t, repo)
			sent = nil
			name := "Mine"
			_, err := service.writeLabel(ctx, send, id, &name, nil, false)
			var validation pkgError.ValidationError
			assert.ErrorAs(t, err, &validation)
			_, err = service.writeLabel(ctx, send, id, nil, nil, true)
			assert.ErrorAs(t, err, &validation)
			assert.Empty(t, sent)
		})
	}

	for _, id := range []string{"12", "404"} {
		t.Run("unknown or deleted label "+id, func(t *testing.T) {
			ctx, service, repo := labelTestService(t)
			storedLabels(t, repo)
			sent = nil
			name := "x"
			_, err := service.writeLabel(ctx, send, id, &name, nil, false)
			assert.ErrorIs(t, err, pkgError.ErrLabelNotFound)
			assert.Empty(t, sent)
		})
	}
}

// A rejected label patch is rebuilt from refreshed storage instead of resent,
// so a label another device created meanwhile keeps its ID.
func TestLockAndWriteLabelRebuildsAfterConflict(t *testing.T) {
	ctx, service, repo := labelTestService(t)
	require.NoError(t, repo.UpsertLabel(labelAccount, domainChatStorage.Label{ID: "7", Name: "Lead", Type: "CUSTOM", Action: []byte{}}))
	locks := 0
	lock := func() (func(), error) {
		// The second lock's refresh brings in the label the phone just created.
		if locks++; locks == 2 {
			require.NoError(t, repo.UpsertLabel(labelAccount, domainChatStorage.Label{ID: "8", Name: "Phone", Type: "CUSTOM", Action: []byte{}}))
		}
		return func() {}, nil
	}
	var sent []string
	rejections := 1
	send := func(_ context.Context, patch appstate.PatchInfo) error {
		sent = append(sent, patch.Mutations[0].Index[1])
		if len(sent) <= rejections {
			return fmt.Errorf("%w: conflict", whatsmeow.ErrAppStateUpdate)
		}
		return nil
	}
	name, color := "VIP", 4
	label, err := service.lockAndWriteLabel(ctx, lock, send, "", &name, &color, false)
	require.NoError(t, err)
	assert.Equal(t, "9", label.ID)
	assert.Equal(t, []string{"8", "9"}, sent)

	sent, rejections = nil, 2
	_, err = service.lockAndWriteLabel(ctx, lock, send, "", &name, &color, false)
	assert.ErrorIs(t, err, whatsmeow.ErrAppStateUpdate)
	assert.Len(t, sent, 2, "a second rejection is returned, not retried")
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

	require.NoError(t, repo.UpsertLabel(labelAccount, domainChatStorage.Label{ID: "1", Name: "Lead", Type: "CUSTOM", Action: []byte{}}))
	require.NoError(t, repo.UpsertLabel(labelAccount, domainChatStorage.Label{ID: "2", Name: "Unread", Type: "UNREAD", Action: []byte{}}))
	require.NoError(t, repo.UpsertLabel(labelAccount, domainChatStorage.Label{ID: "3", Name: "Old", Type: "NONE", Deleted: true, Action: []byte{}}))
	var validation pkgError.ValidationError
	assert.ErrorAs(t, service.sendLabelChat(ctx, lids, send, chat, "2", true), &validation, "built-in lists take no chats")
	assert.ErrorIs(t, service.sendLabelChat(ctx, lids, send, chat, "3", true), pkgError.ErrLabelNotFound)
	assert.Empty(t, sent)

	require.NoError(t, service.sendLabelChat(ctx, lids, send, chat, "1", true))
	require.Len(t, sent, 1)
	assert.Equal(t, []string{chat.String()}, targets(sent[0]))
	chats, err := repo.ListChatLabels(labelAccount, []string{chat.String()})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{chat.String(): {"1"}}, chats)

	// The chat predates the mapping and only exists under its LID.
	require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: labelAccount, JID: lid.String()}))
	filtered, err := service.ListChats(ctx, domainChat.ListChatsRequest{LabelID: "1", IncludeLabels: true})
	require.NoError(t, err)
	require.Len(t, filtered.Data, 1)
	assert.Equal(t, 1, filtered.Pagination.Total)
	assert.Equal(t, lid.String(), filtered.Data[0].JID)
	assert.Equal(t, []string{"1"}, filtered.Data[0].Labels)

	require.NoError(t, service.sendLabelChat(ctx, lids, send, chat, "1", false))
	require.Len(t, sent, 2)
	assert.Equal(t, []string{chat.String(), lid.String()}, targets(sent[1]), "removal clears the LID spelling too")
	for _, mutation := range sent[1].Mutations {
		assert.False(t, mutation.Value.GetLabelAssociationAction().GetLabeled())
	}
	chats, err = repo.ListChatLabels(labelAccount, []string{chat.String(), lid.String()})
	require.NoError(t, err)
	assert.Empty(t, chats, "removal clears the stored LID spelling too")

	// An immutable label definition can still be associated with a chat.
	template, err := whatsapp.LabelRecord("4", &waSyncAction.LabelEditAction{
		Name: proto.String("Paid"), Type: waSyncAction.LabelEditAction_PREDEFINED.Enum(), IsImmutable: proto.Bool(true),
	}, 0)
	require.NoError(t, err)
	require.NoError(t, repo.UpsertLabel(labelAccount, template))
	require.NoError(t, service.sendLabelChat(ctx, lids, send, chat, "4", true))
	require.Len(t, sent, 3)
	require.Len(t, sent[2].Mutations, 1)
	assert.Equal(t, []string{appstate.IndexLabelAssociationChat, "4", chat.String()}, sent[2].Mutations[0].Index)
	assert.True(t, sent[2].Mutations[0].Value.GetLabelAssociationAction().GetLabeled())
}

func TestListChatsShowsAndFiltersLabels(t *testing.T) {
	ctx, service, repo := labelTestService(t)
	for _, jid := range []string{"628111@s.whatsapp.net", "628222@s.whatsapp.net"} {
		require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: labelAccount, JID: jid, Name: jid}))
	}
	require.NoError(t, repo.SetChatLabel(labelAccount, domainChatStorage.ChatLabel{ChatJID: "628111@s.whatsapp.net", LabelID: "2", UpdatedAt: 1}, true))
	require.NoError(t, repo.SetChatLabel(labelAccount, domainChatStorage.ChatLabel{ChatJID: "628111@s.whatsapp.net", LabelID: "10", UpdatedAt: 1}, true))

	all, err := service.ListChats(ctx, domainChat.ListChatsRequest{IncludeLabels: true})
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
	assert.Nil(t, filtered.Data[0].Labels, "filtering alone must not add fields to the REST response")

	req := domainChat.GetChatMessagesRequest{ChatJID: filtered.Data[0].JID}
	detail, err := service.GetChatMessages(ctx, req)
	require.NoError(t, err)
	assert.Nil(t, detail.ChatInfo.Labels)
	req.IncludeLabels = true
	detail, err = service.GetChatMessages(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, []string{"2", "10"}, detail.ChatInfo.Labels)
}

func TestLabelsBeforeChatHistoryArrives(t *testing.T) {
	ctx, service, repo := labelTestService(t)
	const jid = "628111@s.whatsapp.net"
	require.NoError(t, repo.SetChatLabel(labelAccount, domainChatStorage.ChatLabel{ChatJID: jid, LabelID: "2"}, true))
	for _, include := range []bool{false, true} {
		detail, err := service.GetChatMessages(ctx, domainChat.GetChatMessagesRequest{ChatJID: jid, IncludeLabels: include})
		require.NoError(t, err)
		assert.Empty(t, detail.Data)
		assert.Equal(t, include, len(detail.ChatInfo.Labels) > 0)
		for _, stamp := range []string{detail.ChatInfo.LastMessageTime, detail.ChatInfo.CreatedAt, detail.ChatInfo.UpdatedAt} {
			parsed, err := time.Parse(time.RFC3339, stamp)
			require.NoError(t, err)
			assert.True(t, parsed.IsZero())
		}
	}
}
