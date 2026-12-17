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

func TestBlastResolvedRecipientSurvivesRecovery(t *testing.T) {
	r := newTestSQLiteRepository(t)
	now := time.Now().UTC()
	const target = "12025550123@s.whatsapp.net"
	createTestBlast(t, r, "a", "acct", "one", now, 2)
	claimTestBlast(t, r, "a", "one", "first", now, 2)
	_, err := r.ReserveBlastRecipient("b", "one", "first", target)
	require.ErrorIs(t, err, sql.ErrNoRows)
	for range 2 {
		reserved, err := r.ReserveBlastRecipient("a", "one", "first", target)
		require.NoError(t, err)
		require.True(t, reserved)
	}
	require.NoError(t, r.RecoverBlasts(now))
	_, err = r.ReserveBlastRecipient("a", "one", "first", target)
	require.ErrorIs(t, err, sql.ErrNoRows)
	claimTestBlast(t, r, "a", "one", "second", now.Add(2*time.Second), 3)
	reserved, err := r.ReserveBlastRecipient("a", "one", "second", target)
	require.NoError(t, err)
	require.False(t, reserved)

	createTestBlast(t, r, "b", "other", "two", now, 1)
	claimTestBlast(t, r, "b", "two", "first", now, 2)
	reserved, err = r.ReserveBlastRecipient("b", "two", "first", target)
	require.NoError(t, err)
	require.True(t, reserved)
}

func TestBlastResolvedRecipientUpgrade(t *testing.T) {
	conn, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "upgrade.db"))
	require.NoError(t, err)
	defer conn.Close()
	r := &SQLiteRepository{db: conn}
	_, err = r.getSchemaVersion()
	require.NoError(t, err)
	for i, migration := range r.getMigrations()[:62] {
		require.NoError(t, r.runMigration(migration, i+1))
	}
	// Older jobs could already contain multiple sends to the same account.
	now := time.Now().UTC()
	const target = "12025550123@s.whatsapp.net"
	createTestBlast(t, r, "a", "acct", "one", now, 3)
	for i, id := range []string{"first", "alias"} {
		claimTestBlast(t, r, "a", "one", id, now, i+2)
		require.NoError(t, r.StoreSentMessage(t.Context(), &domain.Message{
			ID: id, DeviceID: "acct", ChatJID: target, IsFromMe: true, Content: "hello", Timestamp: now,
		}))
		require.NoError(t, r.FinishBlastRecipient("a", "one", id, "sent", "", now))
		now = now.Add(2 * time.Second)
	}
	require.NoError(t, r.InitializeSchema())
	claimTestBlast(t, r, "a", "one", "next", now, 4)
	reserved, err := r.ReserveBlastRecipient("a", "one", "next", target)
	require.NoError(t, err)
	require.False(t, reserved)
}
