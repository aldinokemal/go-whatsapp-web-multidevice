//go:build purego

package sqlite

import (
	"strings"

	"modernc.org/libc"
	_ "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const DriverName = "sqlite"

// ValidVFS mirrors modernc's conflicting-name check and asks the linked
// SQLite registry about the selected VFS without opening a database.
func ValidVFS(names []string) bool {
	if len(names) == 0 {
		return true
	}
	var name string
	for _, value := range names {
		if name != "" && name != value {
			return false
		}
		name = value
	}
	tls := libc.NewTLS()
	defer tls.Close()
	p, err := libc.CString(name)
	if err != nil {
		return false
	}
	defer libc.Xfree(tls, p)
	return sqlite3.Xsqlite3_vfs_find(tls, p) != 0
}

// FormatChatStorageURI formats the URI for chat storage using modernc pragmas
func FormatChatStorageURI(baseURI string, enableWAL bool, enableFK bool) string {
	pragmaParams := []string{"_busy_timeout=30000"}
	if enableWAL {
		pragmaParams = append(pragmaParams, "_pragma=journal_mode(WAL)", "_pragma=synchronous(1)")
	}
	if enableFK {
		pragmaParams = append(pragmaParams, "_pragma=foreign_keys(1)")
	}

	delimiter := "?"
	if strings.Contains(baseURI, "?") {
		delimiter = "&"
	}
	return baseURI + delimiter + strings.Join(pragmaParams, "&")
}
