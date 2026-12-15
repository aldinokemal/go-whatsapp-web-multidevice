package chatstorage

import (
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
