//go:build cgo && !purego

package sqlite

// #include <stdlib.h>
// extern struct sqlite3_vfs *sqlite3_vfs_find(const char *);
import "C"
import "unsafe"

// ValidVFS checks the linked SQLite registry without opening a database.
// The last vfs parameter overrides the earlier values in sqlite3ParseUri.
func ValidVFS(names []string) bool {
	if len(names) == 0 {
		return true
	}
	name := C.CString(names[len(names)-1])
	defer C.free(unsafe.Pointer(name))
	return C.sqlite3_vfs_find(name) != nil
}
