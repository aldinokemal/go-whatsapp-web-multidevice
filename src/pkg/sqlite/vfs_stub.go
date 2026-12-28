//go:build !cgo && !purego

package sqlite

// The go-sqlite3 stub cannot verify a named VFS without CGO.
func ValidVFS(names []string) bool { return len(names) == 0 }
