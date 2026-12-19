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
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	wib := time.FixedZone("WIB", 7*3600)
	for _, m := range []domain.Message{
		// An older chat: its first message of the day lands exactly on UTC midnight.
		{ID: "old", ChatJID: "628000@s.whatsapp.net", DeviceID: "a", IsFromMe: true, Timestamp: day.Add(-time.Nanosecond)},
		{ID: "reply", ChatJID: "628000@s.whatsapp.net", DeviceID: "a", IsFromMe: true, Timestamp: day.In(wib)},
		// Started today. Two messages in its first second are one conversation.
		{ID: "new-1", ChatJID: direct, DeviceID: "a", IsFromMe: true, Timestamp: day.Add(10 * time.Hour)},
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

	for since, want := range map[time.Time][2]int{day: {7, 2}, day.Add(10 * time.Hour): {5, 2}, day.Add(24 * time.Hour): {0, 0}} {
		sent, err := r.CountSentSince(t.Context(), "a", since)
		require.NoError(t, err)
		started, err := r.CountChatsStartedSince(t.Context(), "a", since)
		require.NoError(t, err)
		require.Equal(t, want, [2]int{sent, started}, since)
	}
	for _, tc := range []struct {
		device string
		chats  []string
		want   bool
	}{
		{"a", []string{"628999@s.whatsapp.net", lid}, true},
		{"a", []string{"628333@s.whatsapp.net"}, true},
		{"a", []string{"628999@s.whatsapp.net"}, false},
		{"b", []string{lid, "628000@s.whatsapp.net"}, false},
	} {
		known, err := r.HasChatHistory(t.Context(), tc.device, tc.chats...)
		require.NoError(t, err)
		require.Equal(t, tc.want, known, tc)
	}
}

func TestDeferBlastAccountNeverShortensACooldown(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	createTestBlast(t, r, "a", "acct", "one", now, 1)
	require.NoError(t, r.DeferBlastAccount("acct", now.Add(time.Hour)))
	require.NoError(t, r.DeferBlastAccount("acct", now.Add(time.Minute)))
	claimTestBlast(t, r, "a", "one", "early", now.Add(time.Hour-time.Nanosecond), 0)
	due, err := r.DueBlasts(now.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, due, 1)
	claimTestBlast(t, r, "a", "one", "msg", now.Add(time.Hour), 2)
}
