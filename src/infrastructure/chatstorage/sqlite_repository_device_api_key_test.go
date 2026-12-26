package chatstorage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/require"
)

func TestDeviceAPIKey(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { checkDeviceAPIKey(t, newTestSQLiteRepository(t)) })
	t.Run("postgres", func(t *testing.T) { checkDeviceAPIKey(t, newPostgresTestRepository(t)) })
}

func checkDeviceAPIKey(t *testing.T, r *SQLRepository) {
	ctx := t.Context()
	created := time.Date(2026, 12, 26, 8, 0, 0, 123456789, time.UTC)
	for _, id := range []string{"sales", "support"} {
		require.NoError(t, r.CreateDeviceRecord(ctx, id, created, nil, ""))
	}
	active := func(want bool) {
		t.Helper()
		got, err := r.HasDeviceAPIKeys(ctx)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	byHash := func(hash string, want *domain.DeviceAPIKey) {
		t.Helper()
		got, err := r.DeviceAPIKeyByHash(ctx, hash)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	set := func(key domain.DeviceAPIKey, previous string, want bool) {
		t.Helper()
		changed, err := r.SetDeviceAPIKey(ctx, key, previous)
		require.NoError(t, err)
		require.Equal(t, want, changed)
	}

	active(false)
	first := domain.DeviceAPIKey{DeviceID: "sales", Hash: "hash1", Scopes: "whatsapp:read", CreatedAt: created}
	set(first, "", true)
	active(true)
	set(first, "", false)
	other := first
	other.DeviceID = "support"
	_, err := r.SetDeviceAPIKey(ctx, other, "")
	require.Error(t, err, "one hash cannot identify multiple devices")
	none, err := r.DeviceAPIKey(ctx, other.DeviceID)
	require.NoError(t, err)
	require.Nil(t, none)

	// Logout and startup reconciliation preserve a slot's active key.
	slot := &domain.DeviceRecord{DeviceID: first.DeviceID, CreatedAt: created}
	ok, err := r.UpdateDeviceSession(slot)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, r.SaveDeviceRecord(slot))
	byHash(first.Hash, &first)

	next := first
	next.Hash, next.Scopes = "hash2", "whatsapp:read whatsapp:send"
	set(next, first.Hash, true)
	byHash(first.Hash, nil)
	keys, err := r.ListDeviceAPIKeyScopes(ctx, []string{"sales", "support", "missing"})
	require.NoError(t, err)
	require.Equal(t, map[string]domain.DeviceAPIKey{
		"sales": {DeviceID: "sales", CreatedAt: created, Scopes: next.Scopes},
	}, keys)
	keys, err = r.ListDeviceAPIKeyScopes(ctx, []string{"support"})
	require.NoError(t, err)
	require.Empty(t, keys)
	revoke := domain.DeviceAPIKey{DeviceID: first.DeviceID, CreatedAt: created}
	set(revoke, first.Hash, false)
	got, err := r.DeviceAPIKey(ctx, first.DeviceID)
	require.NoError(t, err)
	require.Equal(t, &next, got)
	set(revoke, next.Hash, true)
	byHash(next.Hash, nil)
	active(false)

	set(first, "", true)
	require.NoError(t, r.PurgeDeviceData(first.DeviceID))
	byHash(first.Hash, nil)
	_, err = r.DeviceAPIKey(ctx, first.DeviceID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.NoError(t, r.CreateDeviceRecord(ctx, first.DeviceID, created.Add(time.Nanosecond), nil, ""))
	set(first, "", false)
	active(false)
}

func TestDeviceAPIKeyUpgrade(t *testing.T) {
	conn, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "upgrade.db"))
	require.NoError(t, err)
	defer conn.Close()
	r := &SQLRepository{db: conn}
	_, err = r.getSchemaVersion()
	require.NoError(t, err)
	for i, migration := range r.getMigrations()[:68] {
		require.NoError(t, r.runMigration(migration, i+1))
	}
	require.NoError(t, r.CreateDeviceRecord(t.Context(), "existing", time.Now(), nil, ""))
	require.NoError(t, r.InitializeSchema())
	key, err := r.DeviceAPIKey(t.Context(), "existing")
	require.NoError(t, err)
	require.Nil(t, key)
}

func TestDevicePurgeAccount(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { checkDevicePurgeAccount(t, newTestSQLiteRepository(t)) })
	t.Run("postgres", func(t *testing.T) { checkDevicePurgeAccount(t, newPostgresTestRepository(t)) })
}

func checkDevicePurgeAccount(t *testing.T, r *SQLRepository) {
	ctx := t.Context()
	created := time.Date(2026, 12, 26, 8, 0, 0, 123456789, time.UTC)
	const account = "111@s.whatsapp.net"
	slot := &domain.DeviceRecord{DeviceID: "a", JID: account, CreatedAt: created}
	require.NoError(t, r.SaveDeviceRecord(slot))
	require.NoError(t, r.SaveDeviceRecord(&domain.DeviceRecord{DeviceID: "b", JID: account, CreatedAt: created}))
	check := func(want string) {
		t.Helper()
		records, err := r.ListDeviceRecords()
		require.NoError(t, err)
		require.Len(t, records, 2)
		require.Equal(t, want, records[0].PurgeAccount)
		require.Empty(t, records[1].PurgeAccount, "another slot can share the account")
	}

	require.ErrorIs(t, r.MarkDevicePurge(ctx, "a", created.Add(-time.Nanosecond), account), sql.ErrNoRows)
	require.ErrorIs(t, r.MarkDevicePurge(ctx, "a", created, "222@s.whatsapp.net"), sql.ErrNoRows)
	require.ErrorIs(t, r.MarkDevicePurge(ctx, "missing", created, account), sql.ErrNoRows)
	check("")
	require.NoError(t, r.MarkDevicePurge(ctx, "a", created, account))

	// Open a fresh connection and reconcile the slot as on restart.
	r.db.SetMaxIdleConns(0)
	r = NewStorageRepository(r.db).(*SQLRepository)
	require.NoError(t, r.InitializeSchema())
	check(account)
	require.NoError(t, r.SaveDeviceRecord(slot))
	updated, err := r.UpdateDeviceSession(slot)
	require.NoError(t, err)
	require.True(t, updated)
	check(account)

	slot.JID = ""
	updated, err = r.UpdateDeviceSession(slot)
	require.NoError(t, err)
	require.True(t, updated)
	check("")
	require.Error(t, r.MarkDevicePurge(ctx, "a", created, ""))
	slot.JID = account
	require.NoError(t, r.SaveDeviceRecord(slot))
	require.NoError(t, r.MarkDevicePurge(ctx, "a", created, account))
	slot.JID = "222@s.whatsapp.net"
	require.NoError(t, r.SaveDeviceRecord(slot))
	check("")
}
