package chatstorage

import (
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestLabelStorage(t *testing.T) {
	r := newTestSQLiteRepository(t)
	const account, other = "111@s.whatsapp.net", "222@s.whatsapp.net"
	alice, bob := "628111@s.whatsapp.net", "628222@s.whatsapp.net"

	require.NoError(t, r.ReplaceLabels(other, []domainChatStorage.Label{{ID: "1", Name: "Other", Type: "NONE"}}, []domainChatStorage.ChatLabel{{ChatJID: alice, LabelID: "1"}}))
	require.NoError(t, r.ReplaceLabels(account, []domainChatStorage.Label{
		{ID: "10", Name: "Paid", Color: 4, Type: "PREDEFINED"},
		{ID: "2", Name: "Lead", Color: 1, Type: "CUSTOM"},
	}, []domainChatStorage.ChatLabel{{ChatJID: alice, LabelID: "2"}, {ChatJID: alice, LabelID: "10"}, {ChatJID: bob, LabelID: "2"}}))

	labels, err := r.ListLabels(account)
	require.NoError(t, err)
	require.Equal(t, []domainChatStorage.Label{
		{ID: "2", Name: "Lead", Color: 1, Type: "CUSTOM"},
		{ID: "10", Name: "Paid", Color: 4, Type: "PREDEFINED"},
	}, labels, "numeric IDs sort numerically and other accounts stay out")

	chats, err := r.ListChatLabels(account, []string{alice, "unknown@s.whatsapp.net"})
	require.NoError(t, err)
	require.Equal(t, map[string][]string{alice: {"2", "10"}}, chats)

	// A replace drops what WhatsApp no longer has.
	require.NoError(t, r.ReplaceLabels(account, []domainChatStorage.Label{{ID: "2", Name: "Lead", Type: "CUSTOM"}}, []domainChatStorage.ChatLabel{{ChatJID: bob, LabelID: "2"}}))
	chats, err = r.ListChatLabels(account, []string{alice, bob})
	require.NoError(t, err)
	require.Equal(t, map[string][]string{bob: {"2"}}, chats)

	require.NoError(t, r.UpsertLabel(account, domainChatStorage.Label{ID: "2", Name: "Hot lead", Color: 3, Type: "CUSTOM"}))
	require.NoError(t, r.SetChatLabel(account, alice, "2", true))
	require.NoError(t, r.SetChatLabel(account, alice, "2", true), "adding twice is a no-op")
	require.NoError(t, r.SetChatLabel(account, bob, "2", false))
	labels, err = r.ListLabels(account)
	require.NoError(t, err)
	require.Equal(t, []domainChatStorage.Label{{ID: "2", Name: "Hot lead", Color: 3, Type: "CUSTOM"}}, labels)
	chats, err = r.ListChatLabels(account, []string{alice, bob})
	require.NoError(t, err)
	require.Equal(t, map[string][]string{alice: {"2"}}, chats)

	require.NoError(t, r.DeleteLabel(account, "2"))
	labels, err = r.ListLabels(account)
	require.NoError(t, err)
	require.Empty(t, labels)
	chats, err = r.ListChatLabels(account, []string{alice})
	require.NoError(t, err)
	require.Empty(t, chats, "deleting a label removes its chats")

	chats, err = r.ListChatLabels(other, []string{alice})
	require.NoError(t, err)
	require.Equal(t, map[string][]string{alice: {"1"}}, chats)
}

func TestGetChatsFiltersByLabel(t *testing.T) {
	r := newTestSQLiteRepository(t)
	const account = "111@s.whatsapp.net"
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i, jid := range []string{"628111@s.whatsapp.net", "628222@s.whatsapp.net", "120363@g.us"} {
		require.NoError(t, r.StoreChat(&domainChatStorage.Chat{DeviceID: account, JID: jid, Name: jid, LastMessageTime: now.Add(time.Duration(i) * time.Minute)}))
	}
	require.NoError(t, r.StoreChat(&domainChatStorage.Chat{DeviceID: "222@s.whatsapp.net", JID: "628111@s.whatsapp.net", Name: "other", LastMessageTime: now}))
	require.NoError(t, r.SetChatLabel(account, "628111@s.whatsapp.net", "5", true))
	require.NoError(t, r.SetChatLabel(account, "120363@g.us", "5", true))
	require.NoError(t, r.SetChatLabel(account, "628222@s.whatsapp.net", "6", true))
	require.NoError(t, r.SetChatLabel("222@s.whatsapp.net", "628111@s.whatsapp.net", "5", true))

	filter := &domainChatStorage.ChatFilter{DeviceID: account, LabelID: "5", Limit: 10}
	chats, err := r.GetChats(filter)
	require.NoError(t, err)
	jids := make([]string, 0, len(chats))
	for _, chat := range chats {
		jids = append(jids, chat.JID)
	}
	require.Equal(t, []string{"120363@g.us", "628111@s.whatsapp.net"}, jids)
	total, err := r.GetFilteredChatCount(filter)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
}

func TestPurgeDeviceDataRemovesLabels(t *testing.T) {
	r := newTestSQLiteRepository(t)
	require.NoError(t, r.ReplaceLabels("acct", []domainChatStorage.Label{{ID: "1", Name: "Lead"}}, []domainChatStorage.ChatLabel{{ChatJID: "628111@s.whatsapp.net", LabelID: "1"}}))
	require.NoError(t, r.PurgeDeviceData("slot", "acct"))
	for _, query := range []sqlTemplate{"SELECT count(*) FROM labels", "SELECT count(*) FROM chat_labels"} {
		count, err := r.getCount(query)
		require.NoError(t, err)
		require.Zero(t, count, query)
	}
}
