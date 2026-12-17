package cmd

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/pgtest"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func configureStorage(t *testing.T, uri string) {
	t.Helper()
	oldDB, oldChat := config.DBURI, config.ChatStorageURI
	t.Cleanup(func() { config.DBURI, config.ChatStorageURI = oldDB, oldChat })
	t.Chdir(t.TempDir())
	config.DBURI, config.ChatStorageURI = uri, ""
}

func TestStorageBackendSelection(t *testing.T) {
	configureStorage(t, "file:storages/whatsapp.db")
	db, err := initChatStorage()
	require.NoError(t, err)
	r := chatstorage.NewStorageRepository(db)
	require.NoError(t, r.InitializeSchema())
	require.NoError(t, r.CreateDeviceRecord(t.Context(), "legacy", time.Now(), nil, ""))
	require.NoError(t, r.CreateScheduledSend(&domain.ScheduledSend{ID: "pending", DeviceID: "legacy", MessageType: "text", ScheduledAt: time.Now(), NextRunAt: time.Now()}))
	require.NoError(t, db.Close())
	require.FileExists(t, "storages/chatstorage.db")

	// This was the normal layout for PostgreSQL sessions through v10.2.
	config.DBURI = "postgresql://user:hidden@localhost/gowa"
	for _, override := range []string{"", defaultChatStorageURI} {
		config.ChatStorageURI = override
		db, err = initChatStorage()
		require.NoError(t, err)
		repo := chatstorage.NewStorageRepository(db)
		jobs, err := repo.ListScheduledSendIDs()
		require.NoError(t, err)
		require.Equal(t, []string{"pending"}, jobs)
		devices, err := repo.ListDeviceRecords()
		require.NoError(t, err)
		require.Len(t, devices, 1)
		require.Equal(t, "legacy", devices[0].DeviceID)
		require.NoError(t, db.Close())
	}
	config.ChatStorageURI = "postgres://localhost/override"
	selected, err := chatStorageURI()
	require.NoError(t, err)
	require.Equal(t, config.ChatStorageURI, selected)
	config.ChatStorageURI = "bad://user:hidden@localhost/gowa"
	_, err = initChatStorage()
	require.Error(t, err)
	require.NotContains(t, err.Error(), "hidden")
}

func TestPostgresApplicationStorageRestart(t *testing.T) {
	probe, uri := pgtest.Open(t)
	configureStorage(t, uri)
	open := func() (*sql.DB, domain.IChatStorageRepository) {
		db, err := initChatStorage()
		require.NoError(t, err)
		require.IsType(t, &pq.Driver{}, db.Driver())
		r := chatstorage.NewStorageRepository(db)
		require.NoError(t, r.InitializeSchema())
		return db, r
	}
	db, r := open()
	stamp := time.Date(2026, 12, 14, 12, 0, 0, 123456789, time.UTC)
	require.NoError(t, r.CreateDeviceRecord(t.Context(), "sales", stamp, nil, ""))
	require.NoError(t, r.StoreChat(&domain.Chat{DeviceID: "account", JID: "peer", Name: "Sales", LastMessageTime: stamp}))
	require.NoError(t, r.StoreMessage(&domain.Message{DeviceID: "account", ChatJID: "peer", ID: "message", Content: "Hello", Timestamp: stamp}))
	require.NoError(t, r.CreateScheduledSend(&domain.ScheduledSend{DeviceID: "sales", ID: "schedule", MessageType: "text", Status: "active", ScheduledAt: stamp, NextRunAt: stamp}))
	require.NoError(t, r.CreateBlast(&domain.Blast{DeviceID: "sales", Account: "account", ID: "campaign", MessageType: "text", IntervalSeconds: 2, CreatedAt: stamp}, []domain.BlastRecipient{{Row: 2, Phone: "12025550101", Message: "Hello"}}))
	require.NoError(t, db.Close())
	var count int
	for _, table := range []string{"devices", "chats", "messages", "scheduled_sends", "blasts", "blast_recipients"} {
		require.NoError(t, probe.QueryRow("SELECT count(*) FROM "+table).Scan(&count))
		require.Equal(t, 1, count, table)
	}
	db, r = open()
	defer db.Close()
	devices, err := r.ListDeviceRecords()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.True(t, devices[0].CreatedAt.Equal(stamp))
	msg, err := r.GetMessageByIDChatAndDevice("account", "peer", "message")
	require.NoError(t, err)
	require.NotNil(t, msg)
	require.Equal(t, "Hello", msg.Content)
	require.True(t, msg.Timestamp.Equal(stamp))
	job, err := r.GetScheduledSend("sales", "schedule")
	require.NoError(t, err)
	require.NotNil(t, job)
	b, err := r.GetBlast("sales", "campaign")
	require.NoError(t, err)
	require.NotNil(t, b)
	require.Equal(t, 1, b.Pending)
	_, err = os.Stat("storages/chatstorage.db")
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestFreshStoreProtectsQueuedUploads(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			uri := "file:storages/whatsapp.db"
			if backend == "postgres" {
				_, uri = pgtest.Open(t)
			}
			configureStorage(t, uri)
			for _, dir := range []string{"scheduled", "blasts"} {
				path := filepath.Join("storages", dir, "22222222-3333-4444-8555-666666666666")
				require.NoError(t, os.MkdirAll(path, 0700))
				file := filepath.Join(path, "attachment")
				require.NoError(t, os.WriteFile(file, []byte("queued"), 0600))
				_, err := initChatStorage()
				require.ErrorContains(t, err, dir)
				require.FileExists(t, file)
				require.NoError(t, os.RemoveAll(path))
			}
		})
	}
}

func TestLegacyStoreIgnoresUnmanagedBlastDirectories(t *testing.T) {
	configureStorage(t, "file:storages/whatsapp.db")
	path := filepath.Join("storages", "blasts", "annual-invoices")
	require.NoError(t, os.MkdirAll(path, 0700))
	file := filepath.Join(path, "file.csv")
	require.NoError(t, os.WriteFile(file, []byte("unrelated"), 0600))
	db, err := initChatStorage()
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, chatstorage.NewStorageRepository(db).InitializeSchema())
	require.FileExists(t, file)
}
