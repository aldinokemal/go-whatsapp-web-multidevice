package chatstorage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/require"
)

func legacyMessageTimeRepository(t *testing.T) *SQLiteRepository {
	t.Helper()
	db, err := sql.Open(sqlite.DriverName, sqlite.FormatChatStorageURI(filepath.Join(t.TempDir(), "legacy.db"), true, false))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	repo := &SQLiteRepository{db: db}

	_, err = repo.getSchemaVersion()
	require.NoError(t, err)
	// Version 54 is the last schema that stored driver-specific timestamps.
	for i, migration := range repo.getMigrations()[:54] {
		require.NoError(t, repo.runMigration(migration, i+1))
	}

	return repo
}

func TestDeviceCreationTimeSurvivesDriverChange(t *testing.T) {
	repo := legacyMessageTimeRepository(t)
	// These are the actual pre-Blast encodings of the same instant. Binding
	// time.Time through the current driver would miss the upgrade failure.
	for id, raw := range map[string]string{
		"modernc": "2026-11-18 17:00:00.123456789 +0700 WIB m=+0.123",
		"mattn":   "2026-11-18 05:00:00.123456789-05:00",
	} {
		_, err := repo.db.Exec("INSERT INTO devices(device_id,created_at) VALUES (?,?)", id, raw)
		require.NoError(t, err)
	}
	require.NoError(t, repo.InitializeSchema())
	created := time.Date(2026, 11, 18, 17, 0, 0, 123456789, time.FixedZone("WIB", 7*3600))
	require.NoError(t, repo.CreateDeviceRecord(t.Context(), "new", created, nil, ""))
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "adopted", CreatedAt: created}))
	require.NoError(t, repo.InitializeSchema())
	rows, err := repo.ListDeviceRecords()
	require.NoError(t, err)
	require.Len(t, rows, 4)
	for _, row := range rows {
		require.True(t, created.Equal(row.CreatedAt), row.DeviceID)
		var raw string
		require.NoError(t, repo.db.QueryRow("SELECT CAST(created_at AS TEXT) FROM devices WHERE device_id=?", row.DeviceID).Scan(&raw))
		require.Equal(t, "2026-11-18 10:00:00.123456789+00:00", raw)
		updated, err := repo.UpdateDeviceSession(row)
		require.NoError(t, err)
		require.True(t, updated)
	}
}

func TestMixedOffsetMessageTimestamps(t *testing.T) {
	repo := legacyMessageTimeRepository(t)
	db := repo.db
	const device, chat = "device", "chat"
	base := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: device, JID: chat, Name: chat, LastMessageTime: base}))
	message := func(id string, ts time.Time) *domainChatStorage.Message {
		return &domainChatStorage.Message{ID: id, DeviceID: device, ChatJID: chat, Sender: chat, Content: "hello", Timestamp: ts}
	}
	// Store each driver's historical representation directly, so neither
	// fixture benefits from normalization performed by the new write paths.
	for id, raw := range map[string]string{
		"old-history": "2026-11-18 15:30:00.000000001+05:30",
		"old-live":    "2026-11-18 05:00:00.000000003 -0500 EST",
	} {
		require.NoError(t, repo.StoreMessage(message(id, base)))
		_, err := db.Exec("UPDATE messages SET timestamp = ? WHERE id = ?", raw, id)
		require.NoError(t, err)
	}
	require.NoError(t, repo.InitializeSchema())
	require.NoError(t, repo.InitializeSchema())

	east := time.FixedZone("IST", 5*3600+1800)
	west := time.FixedZone("EST", -5*3600)
	require.NoError(t, repo.StoreMessagesBatch([]*domainChatStorage.Message{message("history", base.In(east))}))
	require.NoError(t, repo.StoreMessage(message("live", base.Add(2*time.Nanosecond).In(west))))

	assertMessages := func(messages []*domainChatStorage.Message, want []string) {
		t.Helper()
		var ids []string
		for _, m := range messages {
			ids = append(ids, m.ID)
		}
		require.Equal(t, want, ids)
	}
	filter := &domainChatStorage.MessageFilter{DeviceID: device, ChatJID: chat}
	got, err := repo.GetMessages(filter)
	require.NoError(t, err)
	want := []string{"old-live", "live", "old-history", "history"}
	assertMessages(got, want)
	for i, m := range got {
		ts := base.Add(time.Duration(len(got)-i-1) * time.Nanosecond)
		require.True(t, m.Timestamp.Equal(ts))
		var raw string
		require.NoError(t, db.QueryRow("SELECT CAST(timestamp AS TEXT) FROM messages WHERE id = ?", m.ID).Scan(&raw))
		require.Equal(t, ts.Format("2006-01-02 15:04:05.999999999-07:00"), raw)
	}

	for _, loc := range []*time.Location{time.UTC, east, west} {
		start, end := base.Add(time.Nanosecond).In(loc), base.Add(2*time.Nanosecond).In(loc)
		filter.StartTime, filter.EndTime = &start, &end
		got, err := repo.GetMessages(filter)
		require.NoError(t, err)
		assertMessages(got, []string{"live", "old-history"})
	}
	found, err := repo.GetMessages(&domainChatStorage.MessageFilter{DeviceID: device, ChatJID: chat, Search: "hello", Limit: 4})
	require.NoError(t, err)
	assertMessages(found, want)
	oldest, err := repo.GetOldestMessageByDevice(device, chat)
	require.NoError(t, err)
	require.NotNil(t, oldest)
	require.Equal(t, "history", oldest.ID)
}

func TestLegacyWritesAfterMessageTimestampMigration(t *testing.T) {
	repo := legacyMessageTimeRepository(t)
	require.NoError(t, repo.runMigration(updateMessageTimestamp, 55))

	// Keep the old writer's connection open across the upgrade. It binds time.Time
	// directly and has none of the upgraded application's formatting code.
	writer, err := repo.db.Conn(t.Context())
	require.NoError(t, err)
	defer writer.Close()
	const insert = `INSERT INTO messages(id, chat_jid, device_id, sender, content, media_type, filename, url, timestamp)
		VALUES (?, 'chat', 'device', 'sender', 'hello', '', '', '', ?)`
	base := time.Date(2026, 11, 18, 23, 0, 0, 0, time.UTC)
	east := time.FixedZone("IST", 5*3600+1800)
	_, err = writer.ExecContext(t.Context(), insert, "between-upgrades", base.In(east))
	require.NoError(t, err)
	require.NoError(t, repo.InitializeSchema())

	_, err = writer.ExecContext(t.Context(), insert, "old-insert", base.Add(time.Nanosecond).In(east))
	require.NoError(t, err)
	_, err = writer.ExecContext(t.Context(), insert, "old-update", base)
	require.NoError(t, err)
	// modernc's legacy encoding includes a zone name and can have a monotonic suffix.
	_, err = writer.ExecContext(t.Context(), "UPDATE messages SET timestamp = ? WHERE id = 'old-update'",
		"2026-11-18 18:00:00.999999999 -0500 EST m=+1.23")
	require.NoError(t, err)
	end := base.Add(999999999 * time.Nanosecond)
	got, err := repo.GetMessages(&domainChatStorage.MessageFilter{
		DeviceID: "device", ChatJID: "chat", StartTime: &base, EndTime: &end,
	})
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, "old-update", got[0].ID)
	require.True(t, got[0].Timestamp.Equal(end))
	require.Equal(t, "old-insert", got[1].ID)
	require.Equal(t, "between-upgrades", got[2].ID)
}

// The invalid value follows a full page of valid rows. No partial rewrite or
// schema-version advance may survive a failed upgrade.
func TestMessageTimestampMigrationRollsBackAndRetries(t *testing.T) {
	repo := legacyMessageTimeRepository(t)
	const original = "2026-11-18 15:30:00.123456789+05:30"
	_, err := repo.db.Exec(`
		WITH RECURSIVE ids(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM ids WHERE i < 513)
		INSERT INTO messages(id, chat_jid, device_id, sender, timestamp)
		SELECT i, 'chat', 'device', 'sender', CASE WHEN i=513 THEN '0001-01-01 broken' ELSE ? END FROM ids`, original)
	require.NoError(t, err)
	err = repo.InitializeSchema()
	require.ErrorContains(t, err, "failed to run migration 55")
	require.ErrorContains(t, err, "message rowid 513")

	var raw string
	const first = "SELECT CAST(timestamp AS TEXT) FROM messages WHERE id = '1'"
	require.NoError(t, repo.db.QueryRow(first).Scan(&raw))
	require.Equal(t, original, raw)
	version, err := repo.getSchemaVersion()
	require.NoError(t, err)
	require.Equal(t, 54, version)

	_, err = repo.db.Exec("UPDATE messages SET timestamp = ? WHERE id = '513'", original)
	require.NoError(t, err)
	require.NoError(t, repo.InitializeSchema())
	require.NoError(t, repo.db.QueryRow(first).Scan(&raw))
	require.Equal(t, "2026-11-18 10:00:00.123456789+00:00", raw)
}

func TestConcurrentMessageTimestampMigration(t *testing.T) {
	repo := legacyMessageTimeRepository(t)
	_, err := repo.db.Exec(`
		WITH RECURSIVE ids(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM ids WHERE i < 600)
		INSERT INTO messages(id, chat_jid, device_id, sender, timestamp)
		SELECT i, 'chat', 'device', 'sender', '2026-11-18 15:30:00+05:30' FROM ids`)
	require.NoError(t, err)

	start, results := make(chan struct{}), make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			// Both instances have already observed schema version 54.
			for i, migration := range repo.getMigrations()[54:] {
				if err := repo.runMigration(migration, 55+i); err != nil {
					results <- err
					return
				}
			}
			results <- nil
		}()
	}
	close(start)
	first, second := <-results, <-results
	require.NoError(t, first)
	require.NoError(t, second)
	var count int
	require.NoError(t, repo.db.QueryRow("SELECT COUNT(*) FROM messages WHERE timestamp = ?", "2026-11-18 10:00:00+00:00").Scan(&count))
	require.Equal(t, 600, count)
}

func TestEarlierSchemaFailureKeepsItsError(t *testing.T) {
	repo := legacyMessageTimeRepository(t)
	// Force migration 54 to retry an ALTER TABLE that has already succeeded.
	_, err := repo.db.Exec("DELETE FROM schema_info WHERE version = 54")
	require.NoError(t, err)
	err = repo.InitializeSchema()
	require.ErrorContains(t, err, "failed to run migration 54")
}

func TestGetMessagesSearchPagesAndCountsTheSameFilteredRows(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	now := time.Date(2026, time.December, 8, 10, 0, 0, 0, time.UTC)
	const device, chat = "device", "chat"
	for _, scope := range [][2]string{{device, chat}, {"another-device", chat}, {device, "another-chat"}} {
		require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: scope[0], JID: scope[1], Name: scope[1], LastMessageTime: now}))
	}
	seed := func(deviceID, chatJID, id, text, media string, fromMe bool, at time.Time) {
		t.Helper()
		require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{DeviceID: deviceID, ChatJID: chatJID, ID: id, Sender: chatJID, Content: text, MediaType: media, IsFromMe: fromMe, Timestamp: at}))
	}
	seed(device, chat, "a", "Mixed Case", "image", true, now)
	seed(device, chat, "b", "mixed case", "image", true, now)
	seed(device, chat, "sender", "mixed case", "image", false, now)
	seed(device, chat, "media", "mixed case", "", true, now)
	seed(device, chat, "search", "different", "image", true, now)
	seed(device, chat, "early", "mixed case", "image", true, now.Add(-time.Hour))
	seed(device, chat, "late", "mixed case", "image", true, now.Add(time.Hour))
	seed("another-device", chat, "device-scope", "mixed case", "image", true, now)
	seed(device, "another-chat", "chat-scope", "mixed case", "image", true, now)

	fromMe := true
	filter := &domainChatStorage.MessageFilter{DeviceID: device, ChatJID: chat, Search: "CASE", MediaOnly: true, IsFromMe: &fromMe, StartTime: &now, EndTime: &now, Limit: 1}
	for i, id := range []string{"b", "a"} {
		filter.Offset = i
		page, err := repo.GetMessages(filter)
		require.NoError(t, err)
		require.Len(t, page, 1)
		require.Equal(t, id, page[0].ID)
	}
	filter.Offset = 2
	page, err := repo.GetMessages(filter)
	require.NoError(t, err)
	require.Empty(t, page)
	total, err := repo.GetFilteredMessageCount(filter)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	filter.DeviceID = ""
	_, err = repo.GetFilteredMessageCount(filter)
	require.Error(t, err)
}
