package chatstorage

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/require"
)

func TestConcurrentUpserts(t *testing.T) {
	db, err := sql.Open(sqlite.DriverName, sqlite.FormatChatStorageURI(filepath.Join(t.TempDir(), "storage.db"), true, true))
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(4)
	repo := &SQLiteRepository{db: db}
	require.NoError(t, repo.InitializeSchema())

	const n = 12
	upsert := func(i int) error {
		poll := &domain.PollDefinition{
			DeviceID: "device", ChatJID: "chat", PollMessageID: "poll", UpdatedAt: time.Unix(1, 0),
		}
		if err := repo.UpsertPollDefinition(poll); err != nil {
			return err
		}
		if err := repo.AppendPollOption("device", "chat", "poll", domain.PollOption{Name: "choice", Hash: strconv.Itoa(i)}); err != nil {
			return err
		}
		if err := repo.StoreMessage(contextTestMessage("device", "chat", "message", "")); err != nil {
			return err
		}
		if err := repo.StoreReaction(&domain.Reaction{DeviceID: "device", ChatJID: "chat", MessageID: "message", ReactorJID: "reader", Emoji: "+"}); err != nil {
			return err
		}
		if err := repo.SaveDeviceRecord(&domain.DeviceRecord{DeviceID: "device"}); err != nil {
			return err
		}
		cfg := &domain.ChatwootDeviceConfig{DeviceID: "device", ChatwootURL: "https://a.example.com", AccountID: 1, InboxID: 2, Enabled: true}
		if err := repo.SaveChatwootDeviceConfig(cfg); err != nil {
			return err
		}
		return repo.UpsertChatwootMessageLink(&domain.ChatwootMessageLink{DeviceID: "device", WhatsAppMessageID: "message", ChatwootConfigID: cfg.ID})
	}

	start := make(chan struct{})
	done := make(chan error, n)
	for i := range n {
		go func() {
			<-start
			done <- upsert(i)
		}()
	}
	close(start)
	for range n {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	got, err := repo.GetPollDefinition("device", "chat", "poll")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Len(t, got.Options, n)
	cfg, err := repo.GetChatwootDeviceConfig("device")
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.Positive(t, cfg.ID)
	count, err := repo.CountChatwootMessageLinksByConfig(cfg.ID)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}
