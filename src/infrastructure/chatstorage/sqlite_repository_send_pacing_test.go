package chatstorage

import (
	"strings"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSendPacingStore(t *testing.T) { testSendPacingStore(t, newTestSQLiteRepository(t)) }

func TestSendPacingMessageLookupsUseIndexes(t *testing.T) {
	r := newTestSQLiteRepository(t)
	for query, args := range map[sqlTemplate][]any{
		r.pruneSendSlotsSQL():   {0, "cutoff"},
		r.recentPhoneSendsSQL(): {"a", "cutoff", "a", "[]"},
	} {
		rows, err := r.bind("EXPLAIN QUERY PLAN "+query).query(r.db, args...)
		require.NoError(t, err)
		var plans []string
		for rows.Next() {
			var detail string
			var i, parent, unused int
			require.NoError(t, rows.Scan(&i, &parent, &unused, &detail))
			plans = append(plans, detail)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		plan := strings.Join(plans, "\n")
		assert.NotContains(t, plan, "idx_messages_device ")
		assert.Contains(t, plan, "sqlite_autoindex_messages_1 (id=?)")
	}
}

func TestPostgresSendPacingStore(t *testing.T) { testSendPacingStore(t, newPostgresTestRepository(t)) }

func testSendPacingStore(t *testing.T, r *SQLRepository) {
	const direct, lid = "628111@s.whatsapp.net", "111@lid"
	initial := r.OutgoingRevision("a")
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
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

	// The minute window counts attempts, including simultaneous outcomes and
	// interrupted sends. The message history above cannot reconstruct them.
	ctx := t.Context()
	now := day.Add(time.Hour)
	at := now.Add(-time.Minute + time.Nanosecond)
	reserve := func(account string) string {
		t.Helper()
		id, err := r.ReserveSendSlot(ctx, account, "dispatched", day)
		require.NoError(t, err)
		return id
	}
	for _, stamp := range []time.Time{now.Add(-time.Minute), at, at, time.Time{}} {
		require.NoError(t, r.FinishSendSlot(ctx, reserve("a"), "dispatched", stamp))
	}
	phone, err := r.RecentPhoneSends(ctx, "a", day.Add(11*time.Hour), nil)
	require.NoError(t, err)
	require.Equal(t, map[string]time.Time{"group": day.Add(11 * time.Hour), "tie-answer": day.Add(14 * time.Hour), "new-lid": day.Add(12*time.Hour + time.Millisecond)}, phone)
	reserve("a")
	reserve("b")
	require.NoError(t, r.RecoverSendSlots(ctx, now))
	recent, err := r.RecentSendTimes(ctx, "a", now, 15)
	require.NoError(t, err)
	require.Equal(t, []time.Time{at, at, now}, recent)
	recent, err = r.RecentSendTimes(ctx, "a", now, 2)
	require.NoError(t, err)
	require.Equal(t, []time.Time{at, now}, recent)

	for _, slot := range []string{"sales", "support"} {
		require.NoError(t, r.SaveDeviceRecord(&domain.DeviceRecord{DeviceID: slot, JID: "shared"}))
	}
	require.NoError(t, r.FinishSendSlot(ctx, reserve("shared"), "message-id", now))
	require.NoError(t, r.PurgeDeviceData("sales", "shared"))
	recent, err = r.RecentSendTimes(ctx, "shared", now, 15)
	require.NoError(t, err)
	require.Equal(t, []time.Time{now}, recent)
	require.NoError(t, r.PurgeDeviceData("support", "shared"))
	slots, err := r.getCount("SELECT COUNT(*) FROM send_pacing_slots WHERE account = ?", "shared")
	require.NoError(t, err)
	require.Zero(t, slots)

	later := now.Add(time.Minute)
	_, err = r.ReserveSendSlot(ctx, "c", "other", later)
	require.NoError(t, err)
	remaining, err := r.getCount("SELECT COUNT(*) FROM send_pacing_slots WHERE account = ?", "a")
	require.NoError(t, err)
	require.Zero(t, remaining)
	recent, err = r.RecentSendTimes(ctx, "b", later, 15)
	require.NoError(t, err)
	require.Empty(t, recent, "idle accounts do not start a new wait on their first request")

	// The server timestamp can lead the local completion time.
	sent := day.Add(12 * time.Hour)
	require.NoError(t, r.FinishSendSlot(ctx, reserve("a"), "new-lid", sent))
	_, err = r.ReserveSendSlot(ctx, "b", "another", sent.Add(time.Minute))
	require.NoError(t, err)
	phone, err = r.RecentPhoneSends(ctx, "a", sent, []string{"group"})
	require.NoError(t, err)
	require.NotContains(t, phone, "new-lid")
	require.Equal(t, day.Add(11*time.Hour), phone["group"])

	// A future server timestamp on an expired send cannot hide a later
	// arrival, even when the account is allowed just one send per minute.
	_, err = r.bind("UPDATE messages SET created_at=? WHERE device_id=? AND id=?").
		exec(r.db, day.Add(10*time.Hour), "a", "tie-answer")
	require.NoError(t, err)
	phone, err = r.RecentPhoneSends(ctx, "a", day.Add(11*time.Hour-30*time.Second), nil)
	require.NoError(t, err)
	require.Equal(t, day.Add(11*time.Hour), phone["group"])
}
