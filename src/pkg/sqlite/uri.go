package sqlite

import (
	"net/url"
	"path/filepath"
	"strings"
)

// FileURI preserves the filename opened by this driver's legacy bare DSN,
// while making SQLite itself honor its mode, cache and other URI options.
func FileURI(uri string) string {
	if strings.HasPrefix(uri, "file:") {
		uri, _, _ = strings.Cut(uri, "#")
		return uri
	}
	name, _, _ := strings.Cut(FormatChatStorageURI(uri, true, true), "?")
	_, query, _ := strings.Cut(uri, "?")
	query, _, _ = strings.Cut(query, "#")
	fileURL := url.URL{Scheme: "file", Path: filepath.ToSlash(name), RawQuery: query}
	if !strings.HasPrefix(fileURL.Path, "/") {
		// file:relative stays relative. Let net/url add an empty authority
		// for absolute paths, including filenames that start with "//".
		fileURL.Opaque = fileURL.EscapedPath()
	}
	return fileURL.String()
}
