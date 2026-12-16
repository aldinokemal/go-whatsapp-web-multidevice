package chatstorage

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	r := newPostgresTestRepository(t)
	tx, err := r.db.Begin()
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.Exec("LOCK TABLE poll_definitions IN SHARE MODE")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- r.StoreSentMessage(ctx, &domain.Message{
			ID: "poll", DeviceID: "a", ChatJID: "chat", Content: "Lunch?", Timestamp: time.Now(),
			Poll: &domain.PollDefinition{DeviceID: "a", ChatJID: "chat", PollMessageID: "poll"},
		})
	}()
	select {
	case err := <-done:
		require.Error(t, err)
		require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	case <-time.After(2 * time.Second):
		_ = tx.Rollback()
		<-done
		t.Fatal("poll write remained blocked past the storage deadline")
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
