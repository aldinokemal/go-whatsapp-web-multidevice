package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestSendPacingStore(t *testing.T) { testSendPacingStore(t, newTestSQLiteRepository(t)) }

func TestPostgresSendPacingStore(t *testing.T) { testSendPacingStore(t, newPostgresTestRepository(t)) }

func testSendPacingStore(t *testing.T, r *SQLRepository) {
	const direct, lid = "628111@s.whatsapp.net", "111@lid"
	initial := r.OutgoingRevision("a")
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	wib := time.FixedZone("WIB", 7*3600)
	for _, m := range []domain.Message{
		// An older chat: its first message of the day lands exactly on UTC midnight.
		{ID: "old", ChatJID: "628000@s.whatsapp.net", DeviceID: "a", IsFromMe: true, Timestamp: day.Add(-time.Nanosecond)},
		{ID: "reply", ChatJID: "628000@s.whatsapp.net", DeviceID: "a", IsFromMe: true, Timestamp: day.In(wib)},
		// Started today. Two messages in its first second are one conversation.
		{ID: "new-1", ChatJID: direct, DeviceID: "a", IsFromMe: true, Timestamp: day.Add(10 * time.Hour)},
		{ID: "call:0", ChatJID: direct, DeviceID: "a", MediaType: "call", Timestamp: day.Add(-time.Hour)},
		{ID: "new-2", ChatJID: direct, DeviceID: "a", IsFromMe: true, Timestamp: day.Add(10 * time.Hour)},
		{ID: "new-lid", ChatJID: lid, DeviceID: "a", IsFromMe: true, Timestamp: day.Add(12*time.Hour + time.Millisecond)},
		// The contact wrote first, so the answer starts nothing.
		{ID: "incoming", ChatJID: "628222@s.whatsapp.net", DeviceID: "a", Timestamp: day.Add(9 * time.Hour)},
		{ID: "answer", ChatJID: "628222@s.whatsapp.net", DeviceID: "a", IsFromMe: true, Timestamp: day.Add(9*time.Hour + time.Minute)},
		// A received message in the answer's own second still came first.
		{ID: "tie-answer", ChatJID: "628444@s.whatsapp.net", DeviceID: "a", IsFromMe: true, Timestamp: day.Add(14 * time.Hour)},
		{ID: "tie-incoming", ChatJID: "628444@s.whatsapp.net", DeviceID: "a", Timestamp: day.Add(14 * time.Hour)},
		// Sent, but neither a direct chat nor a message.
		{ID: "group", ChatJID: "120363000000000042@g.us", DeviceID: "a", IsFromMe: true, Timestamp: day.Add(11 * time.Hour)},
		{ID: "call:1", ChatJID: "628333@s.whatsapp.net", DeviceID: "a", IsFromMe: true, MediaType: "call", Timestamp: day.Add(13 * time.Hour)},
		// Another account's copy of the same chat.
		{ID: "new-1", ChatJID: direct, DeviceID: "b", IsFromMe: true, Timestamp: day.Add(10 * time.Hour)},
	} {
		m.Sender = m.ChatJID
		if m.MediaType == "" {
			m.Content = "hello"
		}
		require.NoError(t, r.StoreMessage(&m), m.ID)
	}

	require.Greater(t, r.OutgoingRevision("a"), initial)
	rev := r.OutgoingRevision("a")
	b := r.OutgoingRevision("b")
	require.NoError(t, r.StoreMessagesBatch([]*domain.Message{
		{DeviceID: "a", ChatJID: direct, ID: "incoming", Content: "hello", Timestamp: day.Add(20 * time.Hour)},
		{DeviceID: "b", ChatJID: direct, ID: "phone", Content: "sent", IsFromMe: true, Timestamp: day},
	}))
	require.Equal(t, rev, r.OutgoingRevision("a"), "other accounts and received messages do not invalidate the count")
	require.Greater(t, r.OutgoingRevision("b"), b)
	for since, want := range map[time.Time][2]int{day: {7, 2}, day.Add(10 * time.Hour): {5, 2}, day.Add(24 * time.Hour): {0, 0}} {
		sent, err := r.SentIDsSince(t.Context(), "a", since)
		require.NoError(t, err)
		started, err := r.ChatStartsSince(t.Context(), "a", since)
		require.NoError(t, err)
		require.Equal(t, want, [2]int{len(sent), len(started)}, since)
	}
	for _, tc := range []struct {
		device, chat, alias string
		want                bool
	}{
		{"a", "628999@s.whatsapp.net", lid, true},
		{"a", "628333@s.whatsapp.net", "", false},
		{"a", "628999@s.whatsapp.net", "", false},
		{"b", lid, "628000@s.whatsapp.net", false},
	} {
		known, err := r.HasChatHistory(t.Context(), tc.device, tc.chat, tc.alias)
		require.NoError(t, err)
		require.Equal(t, tc.want, known, tc)
	}
	// Batch lookup must consider aliases, but ignore calls and other accounts.
	candidates := []domain.PacingChatStart{
		{Chat: direct, At: day.Add(10 * time.Hour).In(wib)},                           // outgoing tie counts once
		{Chat: "111@lid", Alias: "628222@s.whatsapp.net", At: day.Add(9 * time.Hour)}, // incoming tie
		{Chat: "222@lid", Alias: "628000@s.whatsapp.net", At: day},                    // one nanosecond earlier
		{Chat: "628333@s.whatsapp.net", At: day.Add(14 * time.Hour)},                  // only a call
	}
	count, err := r.CountChatStarts(t.Context(), "a", candidates)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	count, err = r.CountChatStarts(t.Context(), "b", candidates)
	require.NoError(t, err)
	require.Equal(t, 3, count)
	count, err = r.CountChatStarts(t.Context(), "a", nil)
	require.NoError(t, err)
	require.Zero(t, count)

	// A second copy under another chat key must not consume a minute slot.
	at := day.Add(12*time.Hour + time.Millisecond)
	require.NoError(t, r.StoreMessage(&domain.Message{
		DeviceID: "a", ChatJID: direct, Sender: direct, ID: "new-lid", IsFromMe: true, Timestamp: at, Content: "hi",
	}))
	recent, err := r.RecentSendTimes(t.Context(), "a", day, 3)
	require.NoError(t, err)
	require.Equal(t, []time.Time{day.Add(11 * time.Hour), at, day.Add(14 * time.Hour)}, recent)
	recent, err = r.RecentSendTimes(t.Context(), "a", at, 15)
	require.NoError(t, err)
	require.Equal(t, []time.Time{at, day.Add(14 * time.Hour)}, recent)
}
