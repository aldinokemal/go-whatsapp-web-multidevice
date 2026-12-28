package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestReactionReplay(t *testing.T) { testReactionReplay(t, newTestSQLiteRepository(t)) }

func TestPostgresReactionReplay(t *testing.T) { testReactionReplay(t, newPostgresTestRepository(t)) }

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
		require.NoError(t, repo.StoreReaction(reaction))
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
	require.NoError(t, repo.StoreReaction(reaction))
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
