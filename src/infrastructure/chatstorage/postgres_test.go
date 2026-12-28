package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/pgtest"
	"github.com/stretchr/testify/require"
)

func newPostgresTestRepository(t *testing.T) *SQLRepository {
	t.Helper()
	db, _ := pgtest.Open(t)
	repo := NewStorageRepository(db).(*SQLRepository)
	require.True(t, repo.postgres)
	require.NoError(t, repo.InitializeSchema())
	return repo
}

func TestPostgresSchema(t *testing.T) {
	db, _ := pgtest.Open(t)
	r := NewStorageRepository(db)
	// A table name collision must roll back all DDL, including the marker.
	_, err := db.Exec("CREATE TABLE messages (unrelated INTEGER)")
	require.NoError(t, err)
	require.Error(t, r.InitializeSchema())
	var clean bool
	require.NoError(t, db.QueryRow("SELECT to_regclass('gowa_schema') IS NULL AND to_regclass('chats') IS NULL").Scan(&clean))
	require.True(t, clean)
	_, err = db.Exec("DROP TABLE messages")
	require.NoError(t, err)
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- r.InitializeSchema() }()
	}
	for range 2 {
		require.NoError(t, <-results)
	}
	require.NoError(t, r.InitializeSchema())
	var tables int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.tables WHERE table_schema=current_schema()`).Scan(&tables))
	require.Equal(t, 16, tables)
	_, err = db.Exec("INSERT INTO gowa_schema (version) VALUES (100000)")
	require.NoError(t, err)
	require.ErrorContains(t, r.InitializeSchema(), "unsupported")
}

func TestStoragePlaceholders(t *testing.T) {
	const q = "SELECT ?2, ?1, ?2, ?, ?10, ?"
	require.Equal(t, q, (&SQLRepository{}).bind(q).text)
	require.Equal(t, "SELECT $2, $1, $2, $3, $10, $11", (&SQLRepository{postgres: true}).bind(q).text)
}

func TestStorageTemplateKeepsValuesSeparate(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var r *SQLRepository
			if backend == "postgres" {
				r = newPostgresTestRepository(t)
			} else {
				r = newTestSQLiteRepository(t)
			}
			const text = "What's next? ?2 or $1"
			filter := &domain.MessageFilter{DeviceID: "slot'?", ChatJID: "chat", Search: text, Limit: 1}
			for _, device := range []string{filter.DeviceID, "other"} {
				require.NoError(t, r.StoreMessagesBatch([]*domain.Message{{
					DeviceID: device, ChatJID: filter.ChatJID, ID: "id", Content: text, Timestamp: time.Now(),
				}}))
			}
			query, args, err := r.filteredMessagesQuery(filter, false)
			require.NoError(t, err)
			require.NotContains(t, r.bind(query).text, text)
			require.Contains(t, args, text)
			total, err := r.GetFilteredMessageCount(filter)
			require.NoError(t, err)
			require.Equal(t, int64(1), total)
			rows, err := r.GetMessages(filter)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, filter.DeviceID, rows[0].DeviceID)
			require.Equal(t, text, rows[0].Content)
		})
	}
}
