// Package xshell reads selected Xshell sessions for an import preview.
package xshell

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/binary"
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
// HasRouteSettings flags source routing for the preview only. Imported sessions
// default to Direct. Group is relative to the selected directory or archive root.
// Version retains the numeric source version. Problem is empty or one of
// encoding, malformed, version, protocol, port, address and timing.
type Record struct {
	// KeyLabel and Archive are temporary grouping hints, never paths.
	KeyLabel         KeyLabel
	Archive          int
	Profile          profile.Profile
	Evidence         AuthEvidence
	Version          string
	Problem          string
	NeedsAuth        bool
	HasRouteSettings bool
}

// AuthEvidence describes populated fields, never their values. KeyMatches
// counts matching filenames in the same archive, without opening private keys.
type AuthEvidence struct {
	Password, UserKey, Passphrase bool
	KeyUnresolved                 bool // Duplicate or invalid reference. No match result.
	KeyMatches                    int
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
	records     []Record
	archiveID   int
	privateKeys int
	entries     int
	input       int64
	decoded     int64
}

// Read accepts .xsh files, Sessions directories and ZIP-format .xts exports.
// A bad container or exceeded budget invalidates the entire selection. Broken
// individual sessions remain visible with a stable Problem code.
func Read(paths []string) ([]Record, error) {
	rows, _, err := ReadPreview(paths)
	return rows, err
}

// ReadPreview also counts non-empty UserKeys/*.pri entries, including
// unreferenced ones. The count describes the source, not the selection.
func ReadPreview(paths []string) ([]Record, int, error) {
	var b batch
	for _, name := range paths {
		if name == "" || !b.visit(name, "", 0) {
			return nil, 0, errSource
		}
	}
	if len(b.records) == 0 {
		return nil, 0, errSource
	}
	return b.records, b.privateKeys, nil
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
		return info.Size() <= maxSession && b.session(f, group, base, nil, nil)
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
	// The input size was checked in visit. Validate and decode the same
	// snapshot so a file change cannot invalidate the directory checks.
	raw := make([]byte, size)
	if _, err := io.ReadFull(f, raw); err != nil || !validZIPDirectory(raw, maxEntries-b.entries) {
		return false
	}
	z, err := zip.NewReader(bytes.NewReader(raw), size)
	if err != nil || len(z.File) > maxEntries-b.entries {
		return false
	}
	b.entries += len(z.File)
	type sessionFile struct {
		entry       *zip.File
		group, base string
	}
	var sessions []sessionFile
	keys := make(map[string]int)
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
		case ".pri":
			if len(parts) >= 2 && strings.EqualFold(parts[len(parts)-2], "UserKeys") &&
				entry.UncompressedSize64 > 0 && len(base) > len(".pri") {
				keys[strings.ToLower(base)]++
				b.privateKeys++
			}
		case ".xsh":
			if entry.UncompressedSize64 > maxSession || entry.UncompressedSize64 > uint64(maxTotal-b.decoded) {
				return false
			}
			if len(parts) > 1 && (strings.EqualFold(parts[0], "Sessions") || strings.EqualFold(parts[0], "Xshell")) {
				parts = parts[1:]
			}
			sessions = append(sessions, sessionFile{entry, strings.Join(parts[:len(parts)-1], "/"), base})
		}
	}
	// Xtransport may list sessions before their keys. Keep the index local
	// to this archive even when multiple exports are selected together.
	b.archiveID++
	for _, file := range sessions {
		r, err := file.entry.Open()
		if err != nil {
			return false
		}
		ok := b.session(r, file.group, file.base, file.entry, keys)
		if r.Close() != nil || !ok {
			return false
		}
	}
	return len(sessions) > 0
}

// archive/zip allocates records until it encounters a non-directory header,
// even when the declared count is small. Walk the exact directory first,
// accepting only single-disk, classic ZIP within the selection budget.
func validZIPDirectory(raw []byte, budget int) bool {
	const endLen, centralLen, localLen = 22, 46, 30
	const dataDescriptorFlag = 1 << 3
	if len(raw) < endLen || !bytes.HasPrefix(raw, []byte("PK\x03\x04")) {
		return false
	}
	end := bytes.LastIndex(raw[:len(raw)-endLen+4], []byte("PK\x05\x06"))
	if end < 0 {
		return false
	}
	footer := raw[end:]
	le := binary.LittleEndian
	count := int(le.Uint16(footer[10:]))
	start := int(le.Uint32(footer[16:]))
	if le.Uint32(footer[4:]) != 0 || int(le.Uint16(footer[8:])) != count || count == 0 || count > budget ||
		start < 0 || start > end || uint32(end-start) != le.Uint32(footer[12:]) ||
		endLen+int(le.Uint16(footer[20:])) != len(footer) {
		return false
	}
	dir := raw[start:end]
	for range count {
		if len(dir) < centralLen || string(dir[:4]) != "PK\x01\x02" || le.Uint16(dir[34:]) != 0 {
			return false
		}
		nameLen := int(le.Uint16(dir[28:]))
		length := centralLen + nameLen + int(le.Uint16(dir[30:])) + int(le.Uint16(dir[32:]))
		if nameLen == 0 || nameLen > 4096 || length > len(dir) {
			return false
		}
		// FileHeader.Mode omits the Windows FILE_ATTRIBUTE_REPARSE_POINT
		// bit, including for directory entries.
		if le.Uint32(dir[38:])&0x400 != 0 {
			return false
		}
		// archive/zip uses the local name's length but trusts the central
		// name. Require matching flags, compression method and raw filename
		// even for ignored entries.
		offset := int(le.Uint32(dir[42:]))
		if offset < 0 || offset > start-localLen {
			return false
		}
		local := raw[offset:start]
		body := localLen + nameLen + int(le.Uint16(local[28:]))
		if string(local[:4]) != "PK\x03\x04" || !bytes.Equal(local[6:10], dir[8:12]) ||
			int(le.Uint16(local[26:])) != nameLen || body > len(local) ||
			le.Uint32(dir[20:]) > uint32(len(local)-body) ||
			!bytes.Equal(local[localLen:localLen+nameLen], dir[centralLen:centralLen+nameLen]) {
			return false
		}
		// Without a data descriptor both headers must agree on CRC-32 and
		// both sizes. A shorter central entry could hide a trailing route.
		if le.Uint16(dir[8:])&dataDescriptorFlag == 0 && !bytes.Equal(local[14:26], dir[16:28]) {
			return false
		}
		dir = dir[length:]
	}
	return len(dir) == 0
}

func (b *batch) session(r io.Reader, group, base string, entry *zip.File, keys map[string]int) bool {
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
	rec.Problem = rec.parse(raw, keys)
	if entry != nil && rec.KeyLabel != (KeyLabel{}) {
		rec.Archive = b.archiveID
	}
	if rec.Problem != "" {
		// Only display source metadata for a rejected record.
		rec = Record{Profile: source, Problem: rec.Problem, Version: rec.Version}
	}
	b.records = append(b.records, rec)
	return true
}
