package chatstorage

import (
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func labelTestRepositories(t *testing.T, test func(t *testing.T, r *SQLRepository)) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			if backend == "postgres" {
				test(t, newPostgresTestRepository(t))
			} else {
				test(t, newTestSQLiteRepository(t))
			}
		})
	}
}

func TestLabelStorage(t *testing.T) {
	labelTestRepositories(t, func(t *testing.T, r *SQLRepository) {
		const account, other = "111@s.whatsapp.net", "222@s.whatsapp.net"
		alice, bob := "628111@s.whatsapp.net", "628222@s.whatsapp.net"
		lead := domainChatStorage.Label{ID: "2", Name: "Lead", Color: 1, Type: "CUSTOM", Action: []byte{1, 2}}
		paid := domainChatStorage.Label{ID: "10", Name: "Paid", Color: 4, Type: "PREDEFINED", Action: []byte{3}}
		gone := domainChatStorage.Label{ID: "11", Type: "NONE", Deleted: true, Action: []byte{4}}

		require.NoError(t, r.ReplaceLabels(other, []domainChatStorage.Label{{ID: "1", Name: "Other", Type: "NONE", Action: []byte{}}}, []domainChatStorage.ChatLabel{{ChatJID: alice, LabelID: "1"}}))
		require.NoError(t, r.ReplaceLabels(account, []domainChatStorage.Label{paid, gone, lead},
			[]domainChatStorage.ChatLabel{{ChatJID: alice, LabelID: "2"}, {ChatJID: alice, LabelID: "10"}, {ChatJID: bob, LabelID: "2"}}))

		labels, err := r.ListLabels(account)
		require.NoError(t, err)
		require.Equal(t, []domainChatStorage.Label{lead, paid, gone}, labels, "numeric IDs sort numerically, tombstones and actions survive, other accounts stay out")

		chats, err := r.ListChatLabels(account, []string{alice, "unknown@s.whatsapp.net"})
		require.NoError(t, err)
		require.Equal(t, map[string][]string{alice: {"2", "10"}}, chats)

		// A replace drops associations WhatsApp no longer has and turns missing
		// labels into tombstones, so their IDs stay taken.
		require.NoError(t, r.ReplaceLabels(account, []domainChatStorage.Label{lead}, []domainChatStorage.ChatLabel{{ChatJID: bob, LabelID: "2"}}))
		removed := paid
		removed.Deleted = true
		chats, err = r.ListChatLabels(account, []string{alice, bob})
		require.NoError(t, err)
		require.Equal(t, map[string][]string{bob: {"2"}}, chats)

		hot := domainChatStorage.Label{ID: "2", Name: "Hot lead", Color: 3, Type: "CUSTOM", Action: []byte{5}, UpdatedAt: 20}
		require.NoError(t, r.UpsertLabel(account, hot))
		require.NoError(t, r.UpsertLabel(account, domainChatStorage.Label{ID: "2", Name: "Stale", Type: "CUSTOM", Action: []byte{9}, UpdatedAt: 10}),
			"an older value is skipped")
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: alice, LabelID: "2", UpdatedAt: 20}, true))
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: alice, LabelID: "2", UpdatedAt: 20}, true), "adding twice is a no-op")
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: bob, LabelID: "2", UpdatedAt: 20}, false))
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: bob, LabelID: "2", UpdatedAt: 10}, true), "an older add cannot undo a newer removal")
		labels, err = r.ListLabels(account)
		require.NoError(t, err)
		require.Equal(t, []domainChatStorage.Label{hot, removed, gone}, labels)
		chats, err = r.ListChatLabels(account, []string{alice, bob})
		require.NoError(t, err)
		require.Equal(t, map[string][]string{alice: {"2"}}, chats)

		require.NoError(t, r.UpsertLabel(account, domainChatStorage.Label{ID: "2", Type: "CUSTOM", Deleted: true, Action: []byte{7}, UpdatedAt: 15}))
		chats, err = r.ListChatLabels(account, []string{alice})
		require.NoError(t, err)
		require.Equal(t, map[string][]string{alice: {"2"}}, chats, "an older deletion keeps the label and its chats")

		tombstone := domainChatStorage.Label{ID: "2", Name: "Hot lead", Type: "CUSTOM", Deleted: true, Action: []byte{6}, UpdatedAt: 30}
		require.NoError(t, r.UpsertLabel(account, tombstone))
		labels, err = r.ListLabels(account)
		require.NoError(t, err)
		require.Equal(t, []domainChatStorage.Label{tombstone, removed, gone}, labels, "a deleted label keeps its row")
		chats, err = r.ListChatLabels(account, []string{alice})
		require.NoError(t, err)
		require.Empty(t, chats, "deleting a label removes its chats")
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: alice, LabelID: "2", UpdatedAt: 25}, true))
		chats, err = r.ListChatLabels(account, []string{alice})
		require.NoError(t, err)
		require.Empty(t, chats, "a delayed add never shows a deleted label")

		// A full read keeps a newer label edit but decides the associations: the
		// phone JID's removal at 50 must not hide the chat's LID association at 40.
		require.NoError(t, r.UpsertLabel(account, domainChatStorage.Label{ID: "3", Name: "Hot", Type: "CUSTOM", Action: []byte{}, UpdatedAt: 50}))
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: bob, LabelID: "3", UpdatedAt: 50}, false))
		require.NoError(t, r.ReplaceLabels(account, []domainChatStorage.Label{tombstone, {ID: "3", Name: "Lead", Type: "CUSTOM", Action: []byte{}, UpdatedAt: 40}},
			[]domainChatStorage.ChatLabel{{ChatJID: bob, LabelID: "3", UpdatedAt: 40}}))
		labels, err = r.ListLabels(account)
		require.NoError(t, err)
		require.Equal(t, "Hot", labels[1].Name)
		chats, err = r.ListChatLabels(account, []string{bob})
		require.NoError(t, err)
		require.Equal(t, map[string][]string{bob: {"3"}}, chats)

		// REMOVE can omit its timestamp. It still deletes an existing label
		// and reserves an ID the local store has never seen.
		require.NoError(t, r.ReplaceLabels(account, []domainChatStorage.Label{
			{ID: "3", Deleted: true, Action: []byte{}},
			{ID: "12", Deleted: true, Action: []byte{}},
		}, nil))
		labels, err = r.ListLabels(account)
		require.NoError(t, err)
		require.Len(t, labels, 5)
		require.True(t, labels[1].Deleted)
		require.EqualValues(t, 50, labels[1].UpdatedAt)
		require.True(t, labels[4].Deleted)

		chats, err = r.ListChatLabels(other, []string{alice})
		require.NoError(t, err)
		require.Equal(t, map[string][]string{alice: {"1"}}, chats)
	})
}

func TestGetChatsFiltersByLabel(t *testing.T) {
	labelTestRepositories(t, func(t *testing.T, r *SQLRepository) {
		const account = "111@s.whatsapp.net"
		now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		for i, jid := range []string{"628111@s.whatsapp.net", "628222@s.whatsapp.net", "120363@g.us"} {
			require.NoError(t, r.StoreChat(&domainChatStorage.Chat{DeviceID: account, JID: jid, Name: jid, LastMessageTime: now.Add(time.Duration(i) * time.Minute)}))
		}
		require.NoError(t, r.StoreChat(&domainChatStorage.Chat{DeviceID: "222@s.whatsapp.net", JID: "628111@s.whatsapp.net", Name: "other", LastMessageTime: now}))
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: "628111@s.whatsapp.net", LabelID: "5", UpdatedAt: 1}, true))
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: "120363@g.us", LabelID: "5", UpdatedAt: 1}, true))
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: "628222@s.whatsapp.net", LabelID: "6", UpdatedAt: 1}, true))
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: "628222@s.whatsapp.net", LabelID: "5", UpdatedAt: 1}, false))
		require.NoError(t, r.SetChatLabel("222@s.whatsapp.net", domainChatStorage.ChatLabel{ChatJID: "628111@s.whatsapp.net", LabelID: "5", UpdatedAt: 1}, true))

		// Both associations resolve to one label. A PN-only removal leaves the
		// stored PN chat visible via the LID, including in the paginated count.
		pn, lid := "628111@s.whatsapp.net", "123@lid"
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: lid, AliasJID: pn, LabelID: "5", UpdatedAt: 40}, true))
		labels, err := r.ListChatLabels(account, []string{pn, lid})
		require.NoError(t, err)
		require.Equal(t, map[string][]string{pn: {"5"}, lid: {"5"}}, labels)
		// A failed lookup writes no alias and must keep the saved one.
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: lid, LabelID: "5", UpdatedAt: 45}, true))
		labels, err = r.ListChatLabels(account, []string{pn})
		require.NoError(t, err)
		require.Equal(t, map[string][]string{pn: {"5"}}, labels)
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: pn, AliasJID: lid, LabelID: "5", UpdatedAt: 50}, false))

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
		require.NoError(t, r.SetChatLabel(account, domainChatStorage.ChatLabel{ChatJID: lid, AliasJID: pn, LabelID: "5", UpdatedAt: 60}, false))
		total, err = r.GetFilteredChatCount(filter)
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
	})
}

func TestPurgeDeviceDataRemovesLabels(t *testing.T) {
	labelTestRepositories(t, func(t *testing.T, r *SQLRepository) {
		require.NoError(t, r.ReplaceLabels("acct", []domainChatStorage.Label{{ID: "1", Name: "Lead", Action: []byte{}}}, []domainChatStorage.ChatLabel{{ChatJID: "628111@s.whatsapp.net", LabelID: "1"}}))
		require.NoError(t, r.PurgeDeviceData("slot", "acct"))
		for _, query := range []sqlTemplate{"SELECT count(*) FROM labels", "SELECT count(*) FROM chat_labels"} {
			count, err := r.getCount(query)
			require.NoError(t, err)
			require.Zero(t, count, query)
		}
	})
}
