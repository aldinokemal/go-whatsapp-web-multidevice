package cmd

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/require"
)

func TestStartupStopsWhenChatSchemaIsUnreadable(t *testing.T) {
	dir := t.TempDir()
	storage := filepath.Join(dir, "storages")
	require.NoError(t, os.Mkdir(storage, 0700))
	db, err := sql.Open(sqlite.DriverName, filepath.Join(storage, "chatstorage.db"))
	require.NoError(t, err)
	_, err = db.Exec("CREATE TABLE schema_info (invalid INTEGER)")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	// A read-only, missing WhatsApp database also makes a regressed startup exit
	// promptly. The schema failure must be the fatal error, before that point.
	_, stderr, rc := runVersionHelper(t, dir, nil, "rest", "--host=127.0.0.1", "--port=0", "--db-uri=file:storages/missing.db?mode=ro")
	require.Equal(t, 1, rc)
	require.Regexp(t, `(?m)level=fatal.*Failed to initialize chat storage schema`, stderr)
	require.Contains(t, stderr, "version")
}
