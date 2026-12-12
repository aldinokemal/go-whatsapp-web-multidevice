package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChatStoragePragmas(t *testing.T) {
	for _, tc := range []struct {
		name string
		dsn  string
		wal  bool
		sync int
	}{
		{"wal", filepath.Join(t.TempDir(), "wal.db"), true, 1},
		{"rollback", filepath.Join(t.TempDir(), "rollback.db"), false, 2},
		{"memory", ":memory:", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := sql.Open(DriverName, FormatChatStorageURI(tc.dsn, tc.wal, true))
			require.NoError(t, err)
			defer db.Close()
			for query, want := range map[string]int{"PRAGMA busy_timeout": 30000, "PRAGMA synchronous": tc.sync, "PRAGMA foreign_keys": 1} {
				var got int
				require.NoError(t, db.QueryRow(query).Scan(&got))
				require.Equal(t, want, got, query)
			}
		})
	}
}
