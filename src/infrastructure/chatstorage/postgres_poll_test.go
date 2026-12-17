package chatstorage

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
)

func TestPostgresPollReplayAndConcurrentAppends(t *testing.T) {
	repo := newPostgresTestRepository(t)
	original := domain.PollDefinition{
		DeviceID: "device", ChatJID: "chat", PollMessageID: "poll", Question: "Original",
		UpdatedAt: time.Date(2099, 1, 1, 7, 0, 0, 0, time.FixedZone("UTC+7", 7*3600)),
	}
	require.NoError(t, repo.UpsertPollDefinition(&original))
	edited := original
	edited.Question = "Edited"
	edited.UpdatedAt = original.UpdatedAt.UTC().Add(time.Nanosecond)
	require.NoError(t, repo.UpsertPollDefinition(&edited))
	got, err := repo.GetPollDefinitionByIDAndDevice("device", "poll")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.True(t, got.UpdatedAt.Equal(edited.UpdatedAt))

	// A delayed creation and duplicate add-option events can overlap.
	a := domain.PollOption{Name: "A", Hash: "a"}
	b := domain.PollOption{Name: "B", Hash: "b"}
	var writers sync.WaitGroup
	for _, option := range []domain.PollOption{a, b, a} {
		writers.Go(func() {
			assert.NoError(t, repo.AppendPollOption("device", "chat", "poll", option))
		})
	}
	writers.Go(func() { assert.NoError(t, repo.UpsertPollDefinition(&original)) })
	writers.Wait()

	// The server clock is behind the event. An exact replay must still be ignored.
	require.NoError(t, repo.UpsertPollDefinition(&edited))
	got, err = repo.GetPollDefinition("device", "chat", "poll")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "Edited", got.Question)
	require.ElementsMatch(t, []domain.PollOption{a, b}, got.Options)
}

func TestPostgresSentPollHonorsStorageDeadline(t *testing.T) {
	for _, tc := range []struct {
		name      string
		lock      string
		committed bool
	}{
		{"catalogue", "LOCK TABLE poll_definitions IN SHARE MODE", false},
		{"chat read", "LOCK TABLE chats IN ACCESS EXCLUSIVE MODE", true},
		{"chat update", "UPDATE chats SET name = 'Locked'", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newPostgresTestRepository(t)
			const device, peer = "123@s.whatsapp.net", "456@s.whatsapp.net"
			require.NoError(t, r.StoreChat(&domain.Chat{DeviceID: device, JID: peer, Name: "Peer", LastMessageTime: time.Now()}))
			tx, err := r.db.Begin()
			require.NoError(t, err)
			defer tx.Rollback()
			_, err = tx.Exec(tc.lock)
			require.NoError(t, err)
			ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance(device, nil, r))
			ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
			defer cancel()
			msg := (&whatsmeow.Client{}).BuildPollCreation("Lunch?", []string{"Pizza", "Sushi"}, 1)
			done := make(chan error, 1)
			go func() {
				done <- whatsapp.StoreSentMessage(ctx, r, "poll", device, peer, "Lunch?", time.Now(), msg)
			}()
			select {
			case err := <-done:
				require.Error(t, err)
				require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
				if tc.committed {
					require.NotErrorIs(t, err, whatsapp.ErrStoreSentMessage)
				}
			case <-time.After(3 * time.Second):
				_ = tx.Rollback()
				<-done
				t.Fatal("poll storage did not honor its deadline")
			}
			require.NoError(t, tx.Rollback())
			poll, err := r.GetPollDefinition(device, peer, "poll")
			require.NoError(t, err)
			require.Equal(t, tc.committed, poll != nil, "chat refresh must not undo a committed poll")
		})
	}
}

func TestPostgresPollCataloguePrecedesAllMessageChunks(t *testing.T) {
	r := newPostgresTestRepository(t)
	// Deletion locks catalogues before messages. Detect the opposite order
	// deterministically by observing the first chunk inside the transaction.
	_, err := r.db.Exec(`
		CREATE FUNCTION check_poll_order() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF EXISTS (SELECT FROM messages WHERE id = '000') THEN
				RAISE EXCEPTION 'message chunk written before poll catalogue';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER check_poll_order BEFORE INSERT ON poll_definitions
		FOR EACH ROW EXECUTE FUNCTION check_poll_order()`)
	require.NoError(t, err)
	var batch []*domain.Message
	for i := range 201 {
		batch = append(batch, &domain.Message{DeviceID: "a", ChatJID: "chat", ID: fmt.Sprintf("%03d", i), Content: "event", Timestamp: time.Now()})
	}
	batch[200].Poll = &domain.PollDefinition{DeviceID: "a", ChatJID: "chat", PollMessageID: "200"}
	require.NoError(t, r.StoreMessagesBatch(batch))
}

func TestPostgresChatDeletionUsesOneSnapshot(t *testing.T) {
	t.Run("history commit", func(t *testing.T) { checkConcurrentChatDelete(t, false) })
	t.Run("concurrent option update", func(t *testing.T) { checkConcurrentChatDelete(t, true) })
}

func checkConcurrentChatDelete(t *testing.T, update bool) {
	r := newPostgresTestRepository(t)
	ctx := t.Context()
	at := time.Now().Add(-time.Minute)
	const device, chat = "a", "group@g.us"
	require.NoError(t, r.UpsertPollDefinition(&domain.PollDefinition{
		DeviceID: device, ChatJID: chat, PollMessageID: "old", UpdatedAt: at,
	}))

	seedChatMessage(t, r, device, chat, "old", "Lunch?", at)

	// Hold cleanup at its first DELETE while a history batch is uncommitted.
	tx, err := r.db.Begin()
	require.NoError(t, err)
	defer tx.Rollback()
	var pid int
	require.NoError(t, tx.QueryRow("SELECT pg_backend_pid() FROM poll_definitions WHERE poll_message_id = 'old' FOR UPDATE").Scan(&pid))
	cutoff := time.Now()
	if update {
		// Like AppendPollOption, change the locked row before the waiting
		// delete can proceed. The new message must survive a local retry.
		_, err = tx.Exec("UPDATE poll_definitions SET options_json = '[{}]', updated_at = $1 WHERE poll_message_id = 'old'", formatMessageTime(cutoff))
		require.NoError(t, err)
	}
	poll := &domain.PollDefinition{DeviceID: device, ChatJID: chat, PollMessageID: "incoming", Question: "Lunch?", UpdatedAt: at}
	require.NoError(t, r.upsertPollDefinition(ctx, tx, poll))
	message := &domain.Message{DeviceID: device, ChatJID: chat, ID: "incoming", Content: "Lunch?", Timestamp: at}
	require.NoError(t, r.storePostgresMessageBatch(ctx, tx, []*domain.Message{message}, false, poll.CreatedAt))
	if !update {
		cutoff = time.Now()
	}
	done := make(chan error, 1)
	go func() { done <- r.DeleteChatByDevice(device, at, cutoff, chat) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := r.db.QueryRow("SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid)))", pid).Scan(&waiting)
		return err == nil && waiting
	}, 3*time.Second, 10*time.Millisecond)
	require.NoError(t, tx.Commit())
	require.NoError(t, <-done)

	old, err := r.GetPollDefinition(device, chat, "old")
	require.NoError(t, err)
	require.Nil(t, old)
	removed, err := r.GetMessageByIDChatAndDevice(device, chat, "old")
	require.NoError(t, err)
	require.Nil(t, removed)
	saved, err := r.GetPollDefinition(device, chat, "incoming")
	require.NoError(t, err)
	require.NotNil(t, saved)
	got, err := r.GetMessageByIDChatAndDevice(device, chat, "incoming")
	require.NoError(t, err)
	require.NotNil(t, got, "cleanup must not see just the message side of the concurrent commit")
}
