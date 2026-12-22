package storage

import (
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// ForeignPath recognizes saved absolute names only. Never pass them to
// native I/O or silently reinterpret them relative to the current drive.
func ForeignPath(name string) bool {
	if !utf8.ValidString(name) || strings.ContainsRune(name, 0) || filepath.IsAbs(name) {
		return false
	}
	if filepath.Separator == '\\' {
		return path.IsAbs(name) && path.Clean(name) == name
	}
	return windowsPath(name)
}

func windowsPath(name string) bool {
	if strings.HasPrefix(name, `\\`) {
		parts := strings.Split(name[2:], `\`)
		if len(parts) < 2 || parts[0] == "?" || parts[0] == "." || parts[0] == "" || parts[1] == "" {
			return false
		}
	} else if len(name) < 3 || name[1:3] != `:\` || (name[0]|32) < 'a' || (name[0]|32) > 'z' {
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(name, `\\`), `\`) {
		if part == "." || part == ".." || part == "" || strings.Contains(part, "/") {
			return false
		}
	}
	return true
}
