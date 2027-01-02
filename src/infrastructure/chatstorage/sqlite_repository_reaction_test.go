package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestReactionReplay(t *testing.T) { testReactionReplay(t, newTestSQLiteRepository(t)) }

func TestPostgresReactionReplay(t *testing.T) { testReactionReplay(t, newPostgresTestRepository(t)) }

func TestReactionClockUpgrade(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { testReactionClockUpgrade(t, newTestSQLiteRepository(t)) })
	t.Run("postgres", func(t *testing.T) { testReactionClockUpgrade(t, newPostgresTestRepository(t)) })
}

func TestReactionClockCleanupWithoutForeignKeys(t *testing.T) {
	for _, action := range []string{"message", "chat", "device"} {
		t.Run(action, func(t *testing.T) {
			repo := newTestSQLiteRepository(t)
			repo.db.SetMaxOpenConns(1)
			_, err := repo.db.Exec("PRAGMA foreign_keys = OFF")
			require.NoError(t, err)
			at := time.Now().Add(-time.Hour)
			r := domain.Reaction{MessageID: "m", ChatJID: "chat", ReactorJID: "peer",
				Timestamp: at, EmbeddedSenderMS: at.Add(time.Minute).UnixMilli(), EmbeddedID: "r", Emoji: "yes"}
			for _, device := range []string{"b", "a"} {
				r.DeviceID = device
				seedChatMessage(t, repo, device, "chat", "m", "hello", at)
				require.NoError(t, repo.StoreReaction(&r))
			}
			switch action {
			case "message":
				err = repo.DeleteMessageByDevice("a", "m", "chat")
			case "chat":
				err = repo.DeleteChatByDevice("a", time.Now(), time.Now(), "chat")
			case "device":
				err = repo.PurgeDeviceData("a", "a")
			}
			require.NoError(t, err)
			var remaining string
			require.NoError(t, repo.db.QueryRow("SELECT group_concat(device_id) FROM rejected_reaction_clocks").Scan(&remaining))
			require.Equal(t, "b", remaining)

			// Restore an older row first. Its replacement must not be rejected
			// because the same snapshot appeared in the deleted history.
			older := domain.Reaction{DeviceID: "a", ChatJID: "chat", MessageID: "m", ReactorJID: "peer", Timestamp: at}
			require.NoError(t, repo.StoreReaction(&older))
			r.Timestamp = time.UnixMilli(r.EmbeddedSenderMS)
			require.NoError(t, repo.StoreReaction(&r))
			got, err := repo.GetReaction(t.Context(), &r)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, "yes", got.Emoji)
		})
	}
}

func testReactionClockUpgrade(t *testing.T, repo *SQLRepository) {
	if !repo.postgres {
		repo.db.SetMaxOpenConns(1)
		_, err := repo.db.Exec("PRAGMA foreign_keys = ON")
		require.NoError(t, err)
	}
	at := time.Unix(1788249600, 0)
	live := domain.Reaction{DeviceID: "a", ChatJID: "chat", MessageID: "m", ReactorJID: "peer", Emoji: "live", Timestamp: at}
	require.NoError(t, repo.StoreReaction(&live))
	// Recreate the previous schema with an existing reaction.
	if !repo.postgres {
		_, err := repo.db.Exec("DROP TRIGGER delete_reaction_clocks")
		require.NoError(t, err)
	}
	_, err := repo.db.Exec("DROP TABLE rejected_reaction_clocks")
	require.NoError(t, err)
	if repo.postgres {
		_, err = repo.db.Exec("DELETE FROM gowa_schema WHERE version = 13")
	} else {
		_, err = repo.db.Exec("DELETE FROM schema_info WHERE version = 77")
	}
	require.NoError(t, err)
	require.NoError(t, repo.InitializeSchema())
	require.NoError(t, repo.InitializeSchema())

	// A future snapshot loses to the existing row on the first import.
	// Replaying it once the clock catches up must still leave that row alone.
	snapshot := live
	snapshot.Emoji, snapshot.Timestamp = "old", at.Add(-time.Hour)
	snapshot.EmbeddedID, snapshot.EmbeddedSenderMS = "r_%", at.Add(time.Minute).UnixMilli()
	require.NoError(t, repo.StoreReaction(&snapshot))
	require.NoError(t, repo.StoreReaction(&snapshot))
	second := snapshot
	second.EmbeddedID, second.EmbeddedSenderMS = "another", at.Add(2*time.Minute).UnixMilli()
	require.NoError(t, repo.StoreReaction(&second))
	var markers int
	require.NoError(t, repo.db.QueryRow("SELECT COUNT(*) FROM rejected_reaction_clocks").Scan(&markers))
	require.Equal(t, 2, markers)
	snapshot.Timestamp = time.UnixMilli(snapshot.EmbeddedSenderMS)
	require.NoError(t, repo.StoreReaction(&snapshot))
	second.Timestamp = time.UnixMilli(second.EmbeddedSenderMS)
	require.NoError(t, repo.StoreReaction(&second))
	got, err := repo.GetReaction(t.Context(), &live)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "live", got.Emoji)

	// A different event from the same millisecond is still valid.
	snapshot.EmbeddedID, snapshot.Emoji = "r2", "new"
	require.NoError(t, repo.StoreReaction(&snapshot))
	got, err = repo.GetReaction(t.Context(), &live)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "new", got.Emoji)
	require.NoError(t, repo.DeleteMessageByDevice("a", "m", "chat"))
	require.NoError(t, repo.db.QueryRow("SELECT COUNT(*) FROM rejected_reaction_clocks").Scan(&markers))
	require.Zero(t, markers)
}

func TestReactionAliasMessageRead(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { testReactionAliasMessageRead(t, newTestSQLiteRepository(t)) })
	t.Run("postgres", func(t *testing.T) { testReactionAliasMessageRead(t, newPostgresTestRepository(t)) })
}

func testReactionAliasMessageRead(t *testing.T, repo *SQLRepository) {
	const phone, lid, stranger = "15550101140@s.whatsapp.net", "123456@lid", "15550101141@s.whatsapp.net"
	now := time.Unix(1788249600, 0)
	seedChatMessage(t, repo, "a", phone, "m", "hello", now)
	// Senders choose message IDs, so an unrelated chat can reuse one. Its
	// reaction must stay out of every aliased read below.
	seedChatMessage(t, repo, "a", stranger, "m", "unrelated", now)
	require.NoError(t, repo.StoreReaction(&domain.Reaction{DeviceID: "a", ChatJID: stranger, MessageID: "m", ReactorJID: "them", Emoji: "theirs", Timestamp: now}))
	r := &domain.Reaction{DeviceID: "a", ChatJID: lid, MessageID: "m", ReactorJID: "me", Emoji: "first", Timestamp: now}
	require.NoError(t, repo.StoreReaction(r))
	r.ChatJID, r.ChatAlias = phone, lid
	r.Emoji, r.Timestamp = "second", now.Add(time.Second)
	require.NoError(t, repo.StoreReaction(r))
	rows, err := repo.GetMessages(&domain.MessageFilter{DeviceID: "a", ChatJID: phone, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Reactions, 1)
	require.Equal(t, "second", rows[0].Reactions[0].Emoji)
	require.Equal(t, phone, rows[0].Reactions[0].ChatJID)

	// The peer's reactor key can also change when the mapping becomes known.
	// Their replacement or removal must leave the account's reaction alone.
	seedChatMessage(t, repo, "a", lid, "m", "hello", now)
	peer := &domain.Reaction{DeviceID: "a", ChatJID: lid, MessageID: "m", ReactorJID: lid, Emoji: "old", Timestamp: now}
	require.NoError(t, repo.StoreReaction(peer))
	peer.ChatJID, peer.ChatAlias, peer.ReactorJID = phone, lid, phone
	peer.Emoji, peer.Timestamp = "new", now.Add(2*time.Second)
	require.NoError(t, repo.StoreReaction(peer))
	checkBoth := func(want ...string) {
		t.Helper()
		for _, pair := range [][2]string{{lid, phone}, {phone, lid}} {
			rows, err := repo.GetMessages(&domain.MessageFilter{
				DeviceID: "a", ChatJID: pair[0], ReactionChatAlias: pair[1], Limit: 10,
			})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			var got []string
			for _, reaction := range rows[0].Reactions {
				got = append(got, reaction.Emoji)
			}
			require.ElementsMatch(t, want, got)
		}
	}
	checkBoth("second", "new")
	peer.Emoji = ""
	_, err = repo.RemoveReaction(t.Context(), peer)
	require.NoError(t, err)
	checkBoth("second")
	// A replay on the old JID cannot undo a removal at the same time.
	peer.ChatJID, peer.ChatAlias, peer.ReactorJID = lid, phone, lid
	peer.Emoji = "replay"
	require.NoError(t, repo.StoreReaction(peer))
	checkBoth("second")
	peer.Timestamp = peer.Timestamp.Add(time.Second)
	require.NoError(t, repo.StoreReaction(peer))
	checkBoth("second", "replay")
	rows, err = repo.GetMessages(&domain.MessageFilter{DeviceID: "a", ChatJID: stranger, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Reactions, 1)
	require.Equal(t, "theirs", rows[0].Reactions[0].Emoji)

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
