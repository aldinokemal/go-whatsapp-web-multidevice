package chatstorage

import (
	"strconv"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestPostgresChatActivityAndSearch(t *testing.T) {
	r := newPostgresTestRepository(t)
	const peer, group = "123@s.whatsapp.net", "42@g.us"
	now := time.Unix(1800000000, 1).In(time.FixedZone("WIB", 7*3600))
	chat := &domain.Chat{DeviceID: "a", JID: peer, Name: "Peer", LastMessageTime: now, Archived: true}
	require.NoError(t, r.StoreChat(chat))
	chat.Backfill = true
	chat.Archived = false
	chat.EphemeralExpiration = 86400
	require.NoError(t, r.StoreChat(chat))
	current, err := r.GetChatByDevice("a", peer)
	require.NoError(t, err)
	require.Zero(t, current.EphemeralExpiration)
	chat.LastMessageTime = now.UTC().Add(-time.Nanosecond)
	require.NoError(t, r.StoreChat(chat))
	require.NoError(t, r.StoreChat(&domain.Chat{DeviceID: "a", JID: group, Name: "Group 42", LastMessageTime: now}))
	require.NoError(t, r.StoreChat(&domain.Chat{DeviceID: "b", JID: peer, Name: "Peer", TimerPending: true, ArchivePending: true}))
	require.NoError(t, r.StoreChat(&domain.Chat{DeviceID: "b", JID: peer, Name: "Renamed", TimerPending: true, ArchivePending: true}))
	require.NoError(t, r.StoreChat(&domain.Chat{
		DeviceID: "b", JID: peer, Name: "Peer", LastMessageTime: now, Backfill: true, Archived: true, EphemeralExpiration: 86400,
	}))
	initialized, err := r.GetChatByDevice("b", peer)
	require.NoError(t, err)
	require.True(t, initialized.Archived)
	require.EqualValues(t, 86400, initialized.EphemeralExpiration)
	names, err := r.GetPrivateChatNames("a")
	require.NoError(t, err)
	require.Equal(t, map[string]string{peer: "Peer"}, names)
	names[peer] = "Address Book"
	f := &domain.ChatFilter{DeviceID: "a", ContactNames: names, SearchName: "book", IsArchived: new(true)}
	page, err := r.GetChats(f)
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.True(t, page[0].LastMessageTime.Equal(now))
	count, err := r.GetFilteredChatCount(f)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	page, err = r.GetChats(&domain.ChatFilter{DeviceID: "a", UnnamedGroups: true})
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.NoError(t, r.FillGroupSubject("a", group, "Reading club"))
	saved, err := r.GetChatByDevice("a", group)
	require.NoError(t, err)
	require.NotNil(t, saved)
	require.Equal(t, "Reading club", saved.Name)
}

func TestPostgresHistoryAndCalls(t *testing.T) {
	r := newPostgresTestRepository(t)
	assertGroupStatusAnchors(t, r)
	const peer, lid = "123@s.whatsapp.net", "42@lid"
	now := time.Unix(1800000000, 123456789).UTC()
	end := now.Add(time.Nanosecond)
	m := &domain.Message{ID: "m", DeviceID: "a", ChatJID: peer, Sender: peer, Content: "Hello", Timestamp: now, MediaType: "image", MediaKey: []byte{1, 0, 255}}
	require.NoError(t, r.StoreMessagesBatch([]*domain.Message{
		m,
		{ID: "latest", DeviceID: "a", ChatJID: lid, Sender: peer, Content: "Hi", Timestamp: end},
		{ID: "m", DeviceID: "b", ChatJID: peer, Sender: peer, Content: "Other", Timestamp: now.Add(time.Hour)},
	}))
	seedCallRecord(t, r, "a", peer, "call:1", "{}", now.Add(time.Minute))
	recs, total, err := r.GetCallRecords(&domain.CallRecordFilter{DeviceID: "a", ChatJIDs: []string{lid, peer}})
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, recs, 1)
	newest, err := r.GetNewestMessageAnchor(t.Context(), "a", peer, lid)
	require.NoError(t, err)
	require.NotNil(t, newest)
	require.Equal(t, "latest", newest.ID)
	require.True(t, newest.Timestamp.Equal(end))
	oldest, err := r.GetOldestMessageByDevice("a", peer)
	require.NoError(t, err)
	require.NotNil(t, oldest)
	require.Equal(t, m.ID, oldest.ID)
	reaction := &domain.Reaction{DeviceID: "a", ChatJID: peer, MessageID: m.ID, ReactorJID: "author", Emoji: "+", Timestamp: now}
	require.NoError(t, r.StoreReaction(reaction))
	require.NoError(t, r.UpdateMessageMedia("a", peer, m.ID, domain.MessageMedia{FileLength: 1 << 33}))
	f := &domain.MessageFilter{DeviceID: "a", ChatJID: peer, Search: "ELLO", StartTime: &now, EndTime: &now}
	rows, err := r.GetMessages(f)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Reactions, 1)
	require.Equal(t, m.MediaKey, rows[0].MediaKey)
	require.Equal(t, uint64(1)<<33, rows[0].FileLength)
	count, err := r.GetFilteredMessageCount(f)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	m.Sender = "wrong"
	applied, err := r.ApplyMessageEdit(t.Context(), m, "edit", "")
	require.NoError(t, err)
	require.False(t, applied)
	require.NoError(t, r.DeleteMessageByDevice("a", m.ID, peer))
	got, err := r.GetReaction(t.Context(), reaction)
	require.NoError(t, err)
	require.Nil(t, got)
	other, err := r.GetMessageByIDAndDevice("b", m.ID)
	require.NoError(t, err)
	require.NotNil(t, other)
	require.Equal(t, "Other", other.Content)
}

func TestPostgresMessageBatchRepeatedKeyAndRollback(t *testing.T) {
	r := newPostgresTestRepository(t)
	row := func(id, content string) *domain.Message {
		return &domain.Message{ID: id, DeviceID: "a", ChatJID: "chat", Sender: "peer", Content: content, Timestamp: time.Now()}
	}
	first := row("first", "old")
	first.ContextMetadata = "metadata"
	repeated := []*domain.Message{first, row("ignored", ""), row("first", "new")}
	require.NoError(t, r.StoreMessagesBatch(repeated))
	require.Equal(t, "ignored", repeated[1].ID)
	got, err := r.GetMessageByIDAndDevice("a", "first")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "new", got.Content)
	require.Equal(t, "metadata", got.ContextMetadata)
	// The second chunk cannot be bound to a BIGINT. The first must roll back.
	batch := make([]*domain.Message, 201)
	for i := range batch {
		batch[i] = row(strconv.Itoa(i), "message")
	}
	batch[200].ID = "z-last"
	batch[200].FileLength = ^uint64(0)
	require.Error(t, r.StoreMessagesBatch(batch))
	got, err = r.GetMessageByIDAndDevice("a", "0")
	require.NoError(t, err)
	require.Nil(t, got)
	batch[200].FileLength = 1
	require.NoError(t, r.StoreMessagesBatch(batch))
	count, err := r.GetFilteredMessageCount(&domain.MessageFilter{DeviceID: "a", ChatJID: "chat"})
	require.NoError(t, err)
	require.EqualValues(t, 202, count)
}

func TestPostgresSentMessagePreservesConcurrentEdit(t *testing.T) {
	r := newPostgresTestRepository(t)
	ctx := t.Context()
	for i := range 4 {
		original := domain.Message{ID: strconv.Itoa(i), DeviceID: "a", ChatJID: "chat", IsFromMe: true, Sender: "me", Content: "unmodified", Timestamp: time.Now()}
		edit := original
		edit.Content = "edited"
		done := make(chan error, 1)
		go func() { done <- r.StoreSentMessage(ctx, &original) }()
		ok, err := r.ApplyMessageEdit(ctx, &edit, "event", "")
		require.NoError(t, <-done)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, r.StoreSentMessage(ctx, &original))
		got, err := r.GetMessageByIDChatAndDevice("a", "chat", original.ID)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, "edited", got.Content)
		edits, err := r.GetMessageEdits(original.ID, "a")
		require.NoError(t, err)
		require.Len(t, edits, 1)
	}
}

func TestPostgresChatTimerUpdatesOnlyThePairedChats(t *testing.T) {
	r := newPostgresTestRepository(t)
	const phone, lid = "123@s.whatsapp.net", "456@lid"
	for _, device := range []string{"a", "b"} {
		for _, jid := range []string{phone, lid} {
			require.NoError(t, r.StoreChat(&domain.Chat{DeviceID: device, JID: jid, Name: "Peer", Archived: true, TimerPending: true}))
		}
	}
	require.NoError(t, r.UpdateChatTimer("a", phone, lid, 3600))
	for _, jid := range []string{phone, lid} {
		chat, err := r.GetChatByDevice("a", jid)
		require.NoError(t, err)
		require.EqualValues(t, 3600, chat.EphemeralExpiration)
		require.False(t, chat.TimerPending)
		require.True(t, chat.Archived)
		other, err := r.GetChatByDevice("b", jid)
		require.NoError(t, err)
		require.True(t, other.TimerPending)
		require.Zero(t, other.EphemeralExpiration)
	}
}
