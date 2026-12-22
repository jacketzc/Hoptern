// Package xshell reads selected Xshell sessions for an import preview.
package xshell

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"errors"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jacketzc/Hoptern/internal/profile"
)

// A Record is a preview, never a connection request. Skip rows with a Problem.
// Require a user and explicit choices for NeedsAuth and NeedsJump before
// merging. Group is relative to the selected directory or archive's Sessions.
// Version retains the numeric source version. Problem is empty or one of
// encoding, malformed, version, protocol, port, address and timing.
type Record struct {
	Profile   profile.Profile
	Version   string
	Problem   string
	NeedsAuth bool
	NeedsJump bool
}

const (
	maxEntries = 4096
	maxDepth   = 32
	maxSession = 1 << 20
	maxTotal   = 16 << 20
)

// Keep errors independent of paths, input text and library diagnostics.
var errSource = errors.New("unsafe, unreadable or unsupported Xshell source; select .xsh files or a Sessions directory")

type batch struct {
	records []Record
	entries int
	input   int64
	decoded int64
}

// Read accepts .xsh files, Sessions directories and ZIP-format .xts exports.
// A bad container or exceeded budget invalidates the entire selection. Broken
// individual sessions remain visible with a stable Problem code.
func Read(paths []string) ([]Record, error) {
	var b batch
	for _, name := range paths {
		if name == "" || !b.visit(name, "", 0) {
			return nil, errSource
		}
	}
	if len(b.records) == 0 {
		return nil, errSource
	}
	return b.records, nil
}

func (b *batch) visit(name, group string, depth int) bool {
	b.entries++
	if b.entries > maxEntries || depth > maxDepth {
		return false
	}
	f, err := openSource(name)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false
	}
	if info.IsDir() {
		return b.directory(f, group, depth)
	}
	base := filepath.Base(name)
	if !info.Mode().IsRegular() || !validName(base) || info.Size() < 0 || info.Size() > maxTotal-b.input {
		return false
	}
	b.input += info.Size()
	switch strings.ToLower(filepath.Ext(base)) {
	case ".xsh":
		return info.Size() <= maxSession && b.session(f, group, base, nil)
	case ".xts":
		return depth == 0 && b.archive(f, info.Size())
	}
	return false
}

func (b *batch) directory(dir *os.File, group string, depth int) bool {
	// Bound even the number of ignored entries. Do not follow links or
	// interpret auxiliary files (including key stores) as sessions.
	children, err := dir.ReadDir(maxEntries - b.entries + 1)
	if err != nil && err != io.EOF || len(children) > maxEntries-b.entries {
		return false
	}
	slices.SortFunc(children, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, child := range children {
		name, next := child.Name(), group
		if child.Type()&os.ModeSymlink != 0 {
			return false
		}
		if child.IsDir() {
			next = path.Join(group, name)
			if !validName(name) || len(next) > 4096 {
				return false
			}
		} else if !strings.EqualFold(filepath.Ext(name), ".xsh") {
			b.entries++
			if b.entries > maxEntries {
				return false
			}
			continue
		}
		if !b.visit(filepath.Join(dir.Name(), name), next, depth+1) {
			return false
		}
	}
	return true
}

// Validate components before any cleaning, using the same restrictions on
// both OSes. Backslashes in an archive are separators even on Linux.
func validName(name string) bool {
	return name != "" && utf8.ValidString(name) && !strings.ContainsAny(name, "/\\:") &&
		!strings.ContainsFunc(name, unicode.IsControl) && strings.TrimRight(name, " .") == name
}

func (b *batch) archive(f *os.File, size int64) bool {
	var magic [4]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil || string(magic[:]) != "PK\x03\x04" {
		return false
	}
	z, err := zip.NewReader(io.NewSectionReader(f, 0, size), size)
	if err != nil || len(z.File) > maxEntries-b.entries {
		return false
	}
	b.entries += len(z.File)
	start := len(b.records)
	remaining := uint64(size)
	for _, entry := range z.File {
		name := strings.ReplaceAll(entry.Name, "\\", "/")
		if len(name) > 4096 || entry.Flags&1 != 0 || entry.CompressedSize64 > remaining {
			return false
		}
		// Bound compressed work too, including entries that alias one stream.
		remaining -= entry.CompressedSize64
		parts := strings.Split(strings.TrimSuffix(name, "/"), "/")
		if len(parts) > maxDepth {
			return false
		}
		for _, part := range parts {
			if !validName(part) {
				return false
			}
		}
		mode := entry.Mode()
		if mode.IsDir() && mode.Type() == os.ModeDir && entry.UncompressedSize64 == 0 {
			continue
		}
		if !mode.IsRegular() {
			return false
		}
		base := parts[len(parts)-1]
		switch strings.ToLower(path.Ext(base)) {
		case ".zip", ".xts", ".rar", ".7z", ".tar", ".gz":
			return false
		case ".xsh":
			if entry.UncompressedSize64 > maxSession || entry.UncompressedSize64 > uint64(maxTotal-b.decoded) {
				return false
			}
			if len(parts) > 1 && strings.EqualFold(parts[0], "Sessions") {
				parts = parts[1:]
			}
			r, err := entry.Open()
			if err != nil {
				return false
			}
			ok := b.session(r, strings.Join(parts[:len(parts)-1], "/"), base, entry)
			if r.Close() != nil || !ok {
				return false
			}
		}
	}
	return len(b.records) > start
}

func (b *batch) session(r io.Reader, group, base string, entry *zip.File) bool {
	limit := min(maxTotal-b.decoded, maxSession)
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return false
	}
	for _, magic := range []string{"PK\x03\x04", "PK\x05\x06", "PK\x07\x08", "7z\xbc\xaf\x27\x1c", "Rar!\x1a\x07", "\x1f\x8b"} {
		if bytes.HasPrefix(raw, []byte(magic)) {
			return false
		}
	}
	if entry != nil && (uint64(len(raw)) != entry.UncompressedSize64 || crc32.ChecksumIEEE(raw) != entry.CRC32) {
		return false
	}
	b.decoded += int64(len(raw))
	name := strings.TrimSpace(strings.TrimSuffix(base, path.Ext(base)))
	source := profile.Profile{ID: rand.Text(), Name: name, Group: group, Port: 22}
	rec := Record{Profile: source}
	rec.Problem = rec.parse(raw)
	if rec.Problem != "" {
		// Only display source metadata for a rejected record.
		rec.Profile = source
	}
	b.records = append(b.records, rec)
	return true
}
