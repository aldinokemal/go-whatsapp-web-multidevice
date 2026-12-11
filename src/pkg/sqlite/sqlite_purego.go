//go:build purego

package sqlite

import (
	"strings"

	_ "modernc.org/sqlite"
)

const DriverName = "sqlite"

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
