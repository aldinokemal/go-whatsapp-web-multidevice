//go:build !purego

package sqlite

import (
	"net/url"
	"strings"

	_ "github.com/mattn/go-sqlite3"
)

const DriverName = "sqlite3"

// FormatChatStorageURI formats the URI for chat storage using standard SQLite syntax
func FormatChatStorageURI(baseURI string, enableWAL bool, enableFK bool) string {
	u, err := url.Parse(baseURI)
	if err != nil {
		// :memory: is a valid SQLite DSN but not a URL.
		name, query, _ := strings.Cut(baseURI, "?")
		if name != ":memory:" {
			return baseURI
		}
		u = &url.URL{Opaque: name, RawQuery: query}
	}

	q := u.Query()
	if !q.Has("_busy_timeout") && !q.Has("_timeout") {
		q.Set("_busy_timeout", "30000")
	}
	if enableWAL {
		q.Set("_journal_mode", "WAL")
	} else if !q.Has("_synchronous") && !q.Has("_sync") {
		// Match modernc's rollback-journal default. Both use NORMAL with WAL.
		q.Set("_synchronous", "FULL")
	}
	if enableFK {
		q.Set("_foreign_keys", "on")
	}
	u.RawQuery = q.Encode()
	return u.String()
}
