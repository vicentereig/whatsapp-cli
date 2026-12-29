// Package sqliteuri constructs SQLite file URIs from local paths.
package sqliteuri

import (
	"net/url"
	"path/filepath"
)

// File escapes the filename before callers add SQLite connection parameters.
// An unescaped '?' or '#' can silently redirect SQLite to a different file.
func File(path string) string {
	u := url.URL{Path: filepath.ToSlash(path)}
	return "file:" + u.EscapedPath()
}
