package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestReactionReplay(t *testing.T) { testReactionReplay(t, newTestSQLiteRepository(t)) }

func TestPostgresReactionReplay(t *testing.T) { testReactionReplay(t, newPostgresTestRepository(t)) }

func TestReactionAliasMessageRead(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { testReactionAliasMessageRead(t, newTestSQLiteRepository(t)) })
	t.Run("postgres", func(t *testing.T) { testReactionAliasMessageRead(t, newPostgresTestRepository(t)) })
}

func testReactionAliasMessageRead(t *testing.T, repo *SQLRepository) {
	const phone, lid, stranger = "15550101140@s.whatsapp.net", "123456@lid", "15550101141@s.whatsapp.net"
	now := time.Unix(1788249600, 0)
	emojis := func(chat, alias string) []string {
		t.Helper()
		rows, err := repo.GetMessages(&domain.MessageFilter{DeviceID: "a", ChatJID: chat, ChatAlias: alias, Limit: 10})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		found := []string{}
		for _, reaction := range rows[0].Reactions {
			found = append(found, reaction.Emoji)
		}
		return found
	}
	seedChatMessage(t, repo, "a", phone, "m", "hello", now)
	// Senders choose message IDs, so an unrelated chat can reuse one.
	seedChatMessage(t, repo, "a", stranger, "m", "unrelated", now)
	require.NoError(t, repo.StoreReaction(&domain.Reaction{DeviceID: "a", ChatJID: stranger, MessageID: "m", ReactorJID: "them", Emoji: "theirs", Timestamp: now}))

	r := &domain.Reaction{DeviceID: "a", ChatJID: lid, MessageID: "m", ReactorJID: "me", Emoji: "first", Timestamp: now}
	require.NoError(t, repo.StoreReaction(r))
	// The reaction is still under the LID key and the message under the phone key.
	require.Empty(t, emojis(phone, ""))
	require.Equal(t, []string{"first"}, emojis(phone, lid))
	r.ChatJID, r.ChatAlias = phone, lid
	r.Emoji, r.Timestamp = "second", now.Add(time.Second)
	require.NoError(t, repo.StoreReaction(r))
	rows, err := repo.GetMessages(&domain.MessageFilter{DeviceID: "a", ChatJID: phone, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Reactions, 1)
	require.Equal(t, "second", rows[0].Reactions[0].Emoji)
	require.Equal(t, phone, rows[0].Reactions[0].ChatJID)
	// The LID copy of the message reads the reaction that moved to the phone key.
	seedChatMessage(t, repo, "a", lid, "m", "hello", now)
	require.Empty(t, emojis(lid, ""))
	require.Equal(t, []string{"second"}, emojis(lid, phone))
	require.Equal(t, []string{"theirs"}, emojis(stranger, ""))

	// A stale removal can reconcile the key but cannot claim the emoji.
	r.MessageID, r.ChatJID, r.ChatAlias = "other", lid, ""
	require.NoError(t, repo.StoreReaction(r))
	seedChatMessage(t, repo, "a", phone, r.MessageID, "another", now)
	r.ChatJID, r.ChatAlias, r.Emoji, r.Timestamp = phone, lid, "", now
	applied, err := repo.ApplyReaction(r)
	require.NoError(t, err)
	require.False(t, applied)
	got, err := repo.GetReaction(t.Context(), r)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, phone, got.ChatJID)
	require.Equal(t, "second", got.Emoji)
	require.True(t, got.Timestamp.Equal(now.Add(time.Second)))

	r.Timestamp = got.Timestamp
	removed, err := repo.RemoveReaction(t.Context(), r)
	require.NoError(t, err)
	require.Equal(t, "second", removed)
	removed, err = repo.RemoveReaction(t.Context(), r)
	require.NoError(t, err)
	require.Empty(t, removed)
}

func testReactionReplay(t *testing.T, repo *SQLRepository) {
	now := time.Unix(1788249600, 0).UTC()
	reaction := &domain.Reaction{DeviceID: "a", ChatJID: "chat", MessageID: "m", ReactorJID: "peer", Emoji: "live", Timestamp: now}
	require.NoError(t, repo.StoreReaction(reaction))
	if !repo.postgres {
		// Legacy pure-Go SQLite rows keep the writer's local time and offset.
		_, err := repo.db.Exec(`UPDATE message_reactions SET reaction_timestamp = ?`, now.In(time.FixedZone("EST", -5*3600)).String())
		require.NoError(t, err)
	}
	for _, older := range []string{"old", ""} {
		reaction.Emoji, reaction.Timestamp = older, now.Add(-time.Second)
		applied, err := repo.ApplyReaction(reaction)
		require.NoError(t, err)
		require.False(t, applied)
		got, err := repo.GetReaction(t.Context(), reaction)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, "live", got.Emoji)
		require.True(t, now.Equal(got.Timestamp))
	}
	// Without SenderTimestampMS, consecutive live emoji changes can share a second.
	reaction.Emoji, reaction.Timestamp = "new", now
	require.NoError(t, repo.StoreReaction(reaction))
	got, err := repo.GetReaction(t.Context(), reaction)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "new", got.Emoji)

	// A removal must win a tie and survive older and equal-time replays, even
	// across batches. Neither direct reads nor message lists expose it.
	seedChatMessage(t, repo, "a", "chat", "m", "content", now)
	removedAt := now.Add(1900 * time.Millisecond)
	reaction.Timestamp = removedAt
	require.NoError(t, repo.StoreReaction(reaction))
	reaction.Emoji = ""
	applied, err := repo.ApplyReaction(reaction)
	require.NoError(t, err)
	require.True(t, applied)
	for _, at := range []time.Time{now, removedAt} {
		reaction.Emoji, reaction.Timestamp = "stale", at
		require.NoError(t, repo.StoreReaction(reaction))
		got, err = repo.GetReaction(t.Context(), reaction)
		require.NoError(t, err)
		require.Nil(t, got)
	}
	rows, err := repo.GetMessages(&domain.MessageFilter{DeviceID: "a", ChatJID: "chat", Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Empty(t, rows[0].Reactions)
	reaction.Emoji, reaction.Timestamp = "again", removedAt.Add(time.Millisecond)
	require.NoError(t, repo.StoreReaction(reaction))
	got, err = repo.GetReaction(t.Context(), reaction)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "again", got.Emoji)

	reaction.Emoji, reaction.Timestamp = "", time.Time{}
	require.NoError(t, repo.StoreReaction(reaction))
	got, err = repo.GetReaction(t.Context(), reaction)
	require.NoError(t, err)
	require.Nil(t, got)
	require.NoError(t, repo.DeleteMessageByDevice("a", "m", "chat"))
	require.Zero(t, countMessageReactions(t, repo))
}
