package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestReconcileLIDChatSplitHistory(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	// Enforce the message_edits foreign key for the entire test, including
	// moves of edits whose original message has no destination row yet.
	repo.db.SetMaxOpenConns(1)
	_, err := repo.db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	const (
		lid        = "990001@lid"
		phone      = "15550100001@s.whatsapp.net"
		unresolved = "990002@lid"
		deviceA    = "15550100101@s.whatsapp.net"
		deviceB    = "15550100102@s.whatsapp.net"
		quote      = `{"quoted_message_id":"history"}`
	)
	old := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	later := old.Add(time.Hour)
	options := []domain.PollOption{{Name: "Morning", Hash: "a"}, {Name: "Afternoon", Hash: "b"}, {Name: "Evening", Hash: "c"}}

	for _, device := range []string{deviceA, deviceB} {
		for _, chat := range []domain.Chat{
			{JID: lid, Name: "New name", LastMessageTime: later, Archived: true, EphemeralExpiration: 3600},
			{JID: phone, Name: "Old name", LastMessageTime: old},
			{JID: unresolved, Name: "Unmapped"},
		} {
			chat.DeviceID = device
			require.NoError(t, repo.StoreChat(&chat))
		}
		// This LID conversation observed activity after the phone row was last updated.
		_, err := repo.db.Exec("UPDATE chats SET updated_at = ? WHERE device_id = ? AND jid = ?", later, device, lid)
		require.NoError(t, err)
		_, err = repo.db.Exec("UPDATE chats SET updated_at = ? WHERE device_id = ? AND jid = ?", old, device, phone)
		require.NoError(t, err)

		for _, msg := range []domain.Message{
			{ChatJID: lid, ID: "history", Content: "historical text", Sender: lid},
			{ChatJID: lid, ID: "shared", Sender: lid, Content: "original caption", MediaType: "image", Filename: "sample.png", MediaKey: []byte{1, 2}, ContextMetadata: quote},
			{ChatJID: phone, ID: "shared", Sender: lid, Content: "edited caption"},
			{ChatJID: phone, ID: "live", Sender: device, IsFromMe: true, Content: "live text"},
		} {
			msg.DeviceID, msg.Timestamp = device, old
			require.NoError(t, repo.StoreMessage(&msg))
		}
		for _, edit := range []domain.MessageEdit{
			{ChatJID: lid, OriginalMessageID: "history", EditEventID: "edit-history", PreviousContent: "before", NewContent: "historical text", Editor: lid, EditedAt: old},
			{ChatJID: lid, OriginalMessageID: "shared", EditEventID: "edit-early", NewContent: "original caption", Editor: lid, EditedAt: old},
			{ChatJID: phone, OriginalMessageID: "shared", EditEventID: "edit-late", NewContent: "edited caption", Editor: lid, EditedAt: later},
			{ChatJID: phone, OriginalMessageID: "live", EditEventID: "edit-own", NewContent: "live text", Editor: device, EditedAt: later},
		} {
			edit.DeviceID = device
			require.NoError(t, repo.StoreMessageEdit(&edit))
		}
		for _, reaction := range []domain.Reaction{
			{ChatJID: lid, MessageID: "history", ReactorJID: lid, Emoji: "👍", Timestamp: old},
			{ChatJID: lid, MessageID: "shared", ReactorJID: lid, Emoji: "🎉", Timestamp: later},
			{ChatJID: phone, MessageID: "shared", ReactorJID: phone, Emoji: "👍", Timestamp: old},
			{ChatJID: phone, MessageID: "live", ReactorJID: lid, Emoji: "👍", Timestamp: later},
			{ChatJID: lid, MessageID: "shared", ReactorJID: device, Emoji: "❤️", Timestamp: old},
		} {
			reaction.DeviceID = device
			require.NoError(t, repo.StoreReaction(&reaction))
		}
		require.NoError(t, repo.UpsertPollDefinition(&domain.PollDefinition{
			DeviceID: device, ChatJID: lid, PollMessageID: "shared", Question: "Choose a time", Options: options[:2], UpdatedAt: later,
		}))
		require.NoError(t, repo.UpsertPollDefinition(&domain.PollDefinition{
			DeviceID: device, ChatJID: phone, PollMessageID: "shared", Question: "When?", Options: options[1:], UpdatedAt: old,
		}))
		require.NoError(t, repo.UpsertChatwootMessageLink(&domain.ChatwootMessageLink{
			DeviceID: device, WhatsAppChatJID: lid, WhatsAppMessageID: "history", ChatwootMessageID: 17, Direction: "incoming",
		}))
	}

	// Older pure-Go SQLite writers used time.Time.String; the CGO reader
	// returns a zero instant for this representation unless it reads the raw text.
	const legacyLater = "2026-01-10 06:30:00 +0530 IST m=+1.23"
	for _, query := range []string{
		"UPDATE chats SET updated_at=? WHERE device_id=? AND jid=?",
		"UPDATE message_reactions SET reaction_timestamp=? WHERE device_id=? AND reactor_jid=? AND message_id='shared'",
		"UPDATE poll_definitions SET updated_at=? WHERE device_id=? AND chat_jid=? AND poll_message_id='shared'",
	} {
		_, err := repo.db.Exec(query, legacyLater, deviceA, lid)
		require.NoError(t, err)
	}
	_, err = repo.db.Exec("UPDATE message_edits SET edited_at=? WHERE device_id=? AND edit_event_id='edit-late'", legacyLater, deviceA)
	require.NoError(t, err)

	for attempt := 0; attempt < 2; attempt++ {
		require.NoError(t, repo.ReconcileLIDChat(t.Context(), deviceA, lid, phone))
		chat, err := repo.GetChatByDevice(deviceA, phone)
		require.NoError(t, err)
		require.NotNil(t, chat)
		require.Equal(t, "New name", chat.Name)
		require.True(t, chat.LastMessageTime.Equal(later))
		require.True(t, chat.Archived)
		require.EqualValues(t, 3600, chat.EphemeralExpiration)
		source, err := repo.GetChatByDevice(deviceA, lid)
		require.NoError(t, err)
		require.Nil(t, source)
		unmapped, err := repo.GetChatByDevice(deviceA, unresolved)
		require.NoError(t, err)
		require.NotNil(t, unmapped)
		require.Equal(t, "Unmapped", unmapped.Name)

		messages, err := repo.GetMessages(&domain.MessageFilter{DeviceID: deviceA, ChatJID: phone})
		require.NoError(t, err)
		require.Len(t, messages, 3)
		byID := make(map[string]*domain.Message)
		for _, msg := range messages {
			byID[msg.ID] = msg
		}
		for _, id := range []string{"history", "shared", "live"} {
			require.Contains(t, byID, id)
		}
		require.Equal(t, deviceA, byID["live"].Sender)
		require.Equal(t, "live text", byID["live"].Content)
		require.Len(t, byID["live"].Reactions, 1)
		require.Equal(t, phone, byID["live"].Reactions[0].ReactorJID)
		require.Equal(t, phone, byID["history"].Sender)
		require.Equal(t, phone, byID["shared"].Sender)
		require.Equal(t, "historical text", byID["history"].Content)
		require.Len(t, byID["history"].Reactions, 1)
		require.Equal(t, "👍", byID["history"].Reactions[0].Emoji)
		require.Equal(t, phone, byID["history"].Reactions[0].ReactorJID)
		require.Len(t, byID["shared"].Reactions, 2)
		emojis := make(map[string]string)
		for _, r := range byID["shared"].Reactions {
			emojis[r.ReactorJID] = r.Emoji
			if r.ReactorJID == phone {
				require.True(t, r.Timestamp.Equal(later))
			}
		}
		require.Equal(t, map[string]string{phone: "🎉", deviceA: "❤️"}, emojis)
		require.Equal(t, "edited caption", byID["shared"].Content)
		require.Equal(t, "sample.png", byID["shared"].Filename)
		require.Equal(t, []byte{1, 2}, byID["shared"].MediaKey)
		require.JSONEq(t, quote, byID["shared"].ContextMetadata)
		edits, err := repo.GetMessageEdits("history", deviceA)
		require.NoError(t, err)
		require.Len(t, edits, 1)
		require.Equal(t, phone, edits[0].ChatJID)
		require.Equal(t, phone, edits[0].Editor)
		require.Equal(t, "edit-history", edits[0].EditEventID)
		require.Equal(t, "before", edits[0].PreviousContent)
		edits, err = repo.GetMessageEdits("shared", deviceA)
		require.NoError(t, err)
		require.Len(t, edits, 2)
		require.Equal(t, "edit-early", edits[0].EditEventID)
		require.Equal(t, "edit-late", edits[1].EditEventID)
		for _, edit := range edits {
			require.Equal(t, phone, edit.ChatJID)
			require.Equal(t, phone, edit.Editor)
		}
		edits, err = repo.GetMessageEdits("live", deviceA)
		require.NoError(t, err)
		require.Len(t, edits, 1)
		require.Equal(t, deviceA, edits[0].Editor)

		poll, err := repo.GetPollDefinition(deviceA, phone, "shared")
		require.NoError(t, err)
		require.NotNil(t, poll)
		require.True(t, poll.UpdatedAt.Equal(later))
		require.Equal(t, "Choose a time", poll.Question)
		require.Equal(t, options, poll.Options)
		link, err := repo.GetLatestUnreadChatwootMessageLinkByChat(deviceA, phone)
		require.NoError(t, err)
		require.NotNil(t, link)
		require.Equal(t, 17, link.ChatwootMessageID)

		for query, originalCount := range map[string]int{
			"SELECT count(*) FROM messages WHERE device_id = ? AND chat_jid = ?":                  2,
			"SELECT count(*) FROM message_reactions WHERE device_id = ? AND chat_jid = ?":         3,
			"SELECT count(*) FROM message_edits WHERE device_id = ? AND chat_jid = ?":             2,
			"SELECT count(*) FROM poll_definitions WHERE device_id = ? AND chat_jid = ?":          1,
			"SELECT count(*) FROM chatwoot_message_links WHERE device_id = ? AND wa_chat_jid = ?": 1,
		} {
			for device, want := range map[string]int{deviceA: 0, deviceB: originalCount} {
				var count int
				require.NoError(t, repo.db.QueryRow(query, device, lid).Scan(&count))
				require.Equal(t, want, count, "%s %s", device, query)
			}
		}
		other, err := repo.GetChatByDevice(deviceB, phone)
		require.NoError(t, err)
		require.NotNil(t, other)
		require.Equal(t, "Old name", other.Name)
	}
}

func TestReconcileLIDChatRollsBackAndRetries(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const device, lid, phone = "15550100101@s.whatsapp.net", "990001@lid", "15550100001@s.whatsapp.net"
	// The newer phone row contains a number fallback. Retain the human name.
	for jid, name := range map[string]string{lid: "Contact", phone: "15550100001"} {
		require.NoError(t, repo.StoreChat(&domain.Chat{DeviceID: device, JID: jid, Name: name}))
	}
	_, err := repo.db.Exec("UPDATE chats SET updated_at = '2020-01-01 00:00:00' WHERE jid = ?", lid)
	require.NoError(t, err)
	require.NoError(t, repo.StoreMessage(&domain.Message{DeviceID: device, ChatJID: lid, Sender: lid, ID: "first", Content: "history", Timestamp: time.Now()}))
	require.NoError(t, repo.UpsertChatwootMessageLink(&domain.ChatwootMessageLink{DeviceID: device, WhatsAppChatJID: lid, WhatsAppMessageID: "first"}))
	_, err = repo.db.Exec(`CREATE TRIGGER fail_chat_move BEFORE DELETE ON chats
		BEGIN SELECT RAISE(ABORT, 'injected chat write failure'); END`)
	require.NoError(t, err)

	require.Error(t, repo.ReconcileLIDChat(t.Context(), device, lid, phone))
	source, err := repo.GetMessageByIDChatAndDevice(device, lid, "first")
	require.NoError(t, err)
	require.NotNil(t, source)
	dest, err := repo.GetMessageByIDChatAndDevice(device, phone, "first")
	require.NoError(t, err)
	require.Nil(t, dest)
	link, err := repo.GetChatwootMessageLinkByWhatsAppID(device, "first")
	require.NoError(t, err)
	require.NotNil(t, link)
	require.Equal(t, lid, link.WhatsAppChatJID)
	chat, err := repo.GetChatByDevice(device, phone)
	require.NoError(t, err)
	require.NotNil(t, chat)
	require.Equal(t, "15550100001", chat.Name)

	_, err = repo.db.Exec("DROP TRIGGER fail_chat_move")
	require.NoError(t, err)
	require.NoError(t, repo.ReconcileLIDChat(t.Context(), device, lid, phone))
	dest, err = repo.GetMessageByIDChatAndDevice(device, phone, "first")
	require.NoError(t, err)
	require.NotNil(t, dest)
	chat, err = repo.GetChatByDevice(device, phone)
	require.NoError(t, err)
	require.NotNil(t, chat)
	require.Equal(t, "Contact", chat.Name)
}

func TestListLIDChatsFindsOrphanHistoryInOrder(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const (
		device     = "15550100101@s.whatsapp.net"
		phone      = "15550100001@s.whatsapp.net"
		orphan     = "990003@lid"
		unresolved = "990005@lid"
	)
	for _, f := range []struct{ device, jid string }{
		{device, unresolved}, {device, "990001@lid"}, {device, phone},
		{"15550100102@s.whatsapp.net", "990004@lid"},
	} {
		require.NoError(t, repo.StoreChat(&domain.Chat{DeviceID: f.device, JID: f.jid, Name: f.jid}))
	}
	when := time.Date(2026, 3, 1, 16, 0, 0, 0, time.UTC)
	require.NoError(t, repo.StoreMessage(&domain.Message{
		DeviceID: device, ChatJID: orphan, ID: "late-batch", Sender: orphan, Content: "history", Timestamp: when,
	}))
	page, err := repo.ListLIDChats(t.Context(), device, "", 2)
	require.NoError(t, err)
	require.Equal(t, []string{"990001@lid", orphan}, page)
	page, err = repo.ListLIDChats(t.Context(), device, orphan, 2)
	require.NoError(t, err)
	require.Equal(t, []string{unresolved}, page)
	page, err = repo.ListLIDChats(t.Context(), device, unresolved, 2)
	require.NoError(t, err)
	require.Empty(t, page)

	require.NoError(t, repo.ReconcileLIDChat(t.Context(), device, orphan, phone))
	chat, err := repo.GetChatByDevice(device, phone)
	require.NoError(t, err)
	require.NotNil(t, chat)
	require.True(t, chat.LastMessageTime.Equal(when))
	msg, err := repo.GetMessageByIDChatAndDevice(device, phone, "late-batch")
	require.NoError(t, err)
	require.NotNil(t, msg)
	require.Equal(t, "history", msg.Content)
	page, err = repo.ListLIDChats(t.Context(), device, "", 10)
	require.NoError(t, err)
	require.Equal(t, []string{"990001@lid", unresolved}, page)
}

func TestReconcileLIDChatKeepsUnindexedPhoneActivity(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const device, lid, phone = "15550100101@s.whatsapp.net", "990001@lid", "15550100001@s.whatsapp.net"
	history := time.Unix(1000, 0).UTC()
	live := history.Add(time.Hour)
	require.NoError(t, repo.StoreChat(&domain.Chat{DeviceID: device, JID: lid, Name: "Saved contact", LastMessageTime: history}))
	// A sent message may commit before the caller can refresh the chat row.
	require.NoError(t, repo.StoreMessage(&domain.Message{DeviceID: device, ChatJID: phone, ID: "sent", Content: "live", Timestamp: live}))
	require.NoError(t, repo.ReconcileLIDChat(t.Context(), device, lid, phone))
	chat, err := repo.GetChatByDevice(device, phone)
	require.NoError(t, err)
	require.NotNil(t, chat)
	require.True(t, chat.LastMessageTime.Equal(live), "latest phone message must remain visible in chat ordering")
}

func TestReconcileLIDChatConflictingMessagesStayIntact(t *testing.T) {
	const device, lid, phone = "15550100101@s.whatsapp.net", "990001@lid", "15550100001@s.whatsapp.net"
	for _, tc := range []struct {
		name   string
		change func(*domain.Message)
	}{
		{"different direction", func(m *domain.Message) { m.IsFromMe = true; m.Sender = device }},
		{"different sender", func(m *domain.Message) { m.Sender = "15550100002@s.whatsapp.net" }},
		{"different attachment", func(m *domain.Message) { m.FileSHA256 = []byte("different file") }},
		{"different encryption", func(m *domain.Message) { m.MediaKey = []byte("different key") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newTestSQLiteRepository(t)
			history := domain.Message{DeviceID: device, ChatJID: lid, ID: "shared", Sender: lid, Timestamp: time.Unix(1, 0),
				Content: "history", FileSHA256: []byte("file"), MediaKey: []byte("key"), DirectPath: "/old"}
			live := history
			live.ChatJID, live.Sender, live.Content, live.DirectPath = phone, phone, "live", ""
			tc.change(&live)
			for _, msg := range []*domain.Message{&history, &live} {
				require.NoError(t, repo.StoreMessage(msg))
			}
			require.Error(t, repo.ReconcileLIDChat(t.Context(), device, lid, phone))
			for _, expected := range []*domain.Message{&history, &live} {
				got, err := repo.GetMessageByIDChatAndDevice(device, expected.ChatJID, "shared")
				require.NoError(t, err)
				require.NotNil(t, got)
				require.Equal(t, expected.Content, got.Content)
				require.Equal(t, expected.Sender, got.Sender)
				require.Equal(t, expected.IsFromMe, got.IsFromMe)
				require.Equal(t, expected.MediaKey, got.MediaKey)
				require.Equal(t, expected.FileSHA256, got.FileSHA256)
				require.Equal(t, expected.DirectPath, got.DirectPath)
			}
		})
	}
}

func TestReconcileLIDChatCompletesSparseSender(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const device, lid, phone = "15550100101@s.whatsapp.net", "990001@lid", "15550100001@s.whatsapp.net"
	for _, pair := range []struct{ chat, sender string }{{lid, lid}, {phone, ""}} {
		require.NoError(t, repo.StoreMessage(&domain.Message{
			DeviceID: device, ChatJID: pair.chat, ID: "shared", Sender: pair.sender, Timestamp: time.Unix(1, 0), Content: "hello",
		}))
	}
	require.NoError(t, repo.ReconcileLIDChat(t.Context(), device, lid, phone))
	got, err := repo.GetMessageByIDChatAndDevice(device, phone, "shared")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, phone, got.Sender)
}

func TestReconcileLIDChatPreservesCurrentSettingsAfterDelayedImport(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const device, lid, phone = "15550100101@s.whatsapp.net", "990001@lid", "15550100001@s.whatsapp.net"
	before := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	historical := before.Add(time.Hour)
	archivedAt := historical.Add(time.Hour)
	importedAt := archivedAt.Add(time.Hour)
	require.NoError(t, repo.StoreChat(&domain.Chat{
		DeviceID: device, JID: phone, Name: "Current contact", LastMessageTime: before, Archived: true, EphemeralExpiration: 900,
	}))
	require.NoError(t, repo.StoreChat(&domain.Chat{
		DeviceID: device, JID: lid, Name: "Old contact", LastMessageTime: historical, EphemeralExpiration: 60,
	}))
	for jid, writtenAt := range map[string]time.Time{phone: archivedAt, lid: importedAt} {
		_, err := repo.db.Exec("UPDATE chats SET updated_at=? WHERE device_id=? AND jid=?", writtenAt, device, jid)
		require.NoError(t, err)
	}
	for range 2 {
		require.NoError(t, repo.ReconcileLIDChat(t.Context(), device, lid, phone))
		chat, err := repo.GetChatByDevice(device, phone)
		require.NoError(t, err)
		require.NotNil(t, chat)
		require.Equal(t, "Current contact", chat.Name)
		require.True(t, chat.Archived)
		require.EqualValues(t, 900, chat.EphemeralExpiration)
		require.True(t, chat.LastMessageTime.Equal(historical))
		require.True(t, chat.UpdatedAt.Equal(archivedAt))
	}
}
