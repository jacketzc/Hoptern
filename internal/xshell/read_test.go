package xshell

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type member struct {
	name string
	body string
	mode os.FileMode
}

func container(t *testing.T, entries ...member) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, entry := range entries {
		h := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		h.SetMode(entry.mode)
		dst, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dst.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestZIPPreview(t *testing.T) {
	raw := container(t,
		member{"Sessions/", "", os.ModeDir},
		member{"Sessions/研发/测试/甲.XSH", session7 + "User=dev\nAuth=password", 0},
		member{"Sessions/研发/测试/乙.xsh", session8, 0},
		member{"Sessions/bad.xsh", "broken", 0},
		member{"Keys/ignored", session7, 0},
	)
	file := fixture(t, t.TempDir(), "export.XTS", raw)
	rows, err := Read([]string{file})
	if err != nil || len(rows) != 3 {
		t.Fatalf("Read: %v, %d rows", err, len(rows))
	}
	if rows[0].Profile.Name != "甲" || rows[0].Profile.Group != "研发/测试" || rows[0].Version != "7.0" ||
		rows[1].Profile.Name != "乙" || rows[1].Profile.Group != "研发/测试" || rows[1].Version != "8.0.1" ||
		rows[0].Problem != "" || rows[1].Problem != "" || rows[2].Problem != "malformed" {
		t.Fatal("unexpected ZIP preview")
	}
	files, err := os.ReadDir(filepath.Dir(file))
	if err != nil || len(files) != 1 {
		t.Fatal("unexpected extracted data")
	}
}

func TestZIPKeyFilenames(t *testing.T) {
	const auth = session8 + "[Connection:Authentication]\nUserKey="
	raw := container(t,
		member{"UserKeys/team..pri", "opaque", 0},
		member{"UserKeys/team .pri", "opaque", 0},
		member{"UserKeys/sample.pri", "opaque", 0},
		member{"UserKeys/sample.pri.pri", "opaque", 0},
		member{"UserKeys/.pri", "opaque", 0},
		member{"a.xsh", auth + "team..pri", 0},
		member{"b.xsh", auth + "team .pri", 0},
		member{"c.xsh", auth + "sample.pri", 0},
		member{"d.xsh", auth + "team.", 0})
	rows, count, err := ReadPreview([]string{fixture(t, t.TempDir(), "keys.xts", raw)})
	if err != nil || count != 4 || len(rows) != 4 {
		t.Fatalf("expected four keys and four sessions, got %d, %d, %v", count, len(rows), err)
	}
	for i, want := range []int{1, 1, 2, 1} {
		if rows[i].Evidence.KeyMatches != want || (rows[i].Profile.AuthHint == "key") != (want == 1) {
			t.Errorf("wrong key match for session %d", i)
		}
	}
}

func TestZIPAuthenticationEvidence(t *testing.T) {
	dir := t.TempDir()
	const auth = session8 + "[Connection:Authentication]\nUserName=test\n"
	key := member{"Common\\SECSH\\UserKeys\\Example.PRI", "opaque", 0}
	session := member{"Xshell/test.xsh", auth + "UserKey=example\nPassphrase=opaque\nPassword= ", 0}
	first := fixture(t, dir, "a.xts", container(t, session, key,
		member{"UserKeys/unused.pri", "opaque", 0},
		member{"UserKeys/empty.pri", "", 0},
		member{"HostKeys/Example.pri", "opaque", 0},
		member{"UserKeys/example.pub", "opaque", 0}))
	second := fixture(t, dir, "b.xts", container(t, session))
	third := fixture(t, dir, "c.xts", container(t, key,
		member{"UserKeys/example.pri", "other", 0},
		member{"Xshell/test.xsh", auth + "USERKEY=EXAMPLE.pri", 0}))
	loose := fixture(t, dir, "d.xsh", []byte(session.body))
	rows, count, err := ReadPreview([]string{first, second, third, loose})
	if err != nil || count != 4 || len(rows) != 4 {
		t.Fatalf("expected four records and four key entries, got %d, %d, %v", len(rows), count, err)
	}
	for i, matches := range []int{1, 0, 2, 0} {
		r := rows[i]
		want := AuthEvidence{UserKey: true, Passphrase: i != 2, KeyMatches: matches}
		hint := "key"
		if matches > 1 {
			hint = ""
		}
		if r.Evidence != want || !r.NeedsAuth || r.Profile.Auth != "pending" || r.Profile.AuthHint != hint || r.Profile.KeyPath != "" {
			t.Errorf("wrong preview for record %d", i)
		}
	}
	// Even valid metadata must be discarded if another source fails.
	bad := fixture(t, dir, "bad.xts", container(t, key, member{"../bad.xsh", auth, 0}))
	if rows, count, err := ReadPreview([]string{first, bad}); err == nil || rows != nil || count != 0 {
		t.Fatal("partial authentication metadata returned for rejected selection")
	}
}

func reject(t *testing.T, paths ...string) {
	t.Helper()
	if rows, err := Read(paths); err != errSource || rows != nil {
		t.Fatal("expected a generic source error with no partial result")
	}
}

func TestUnsafeArchive(t *testing.T) {
	root := t.TempDir()
	first := fixture(t, root, "valid.xsh", []byte(session7))
	valid := member{"Sessions/ok.xsh", session8, 0}
	for _, entry := range []member{
		{"../bad.xsh", session7, 0},
		{"bad/../file.txt", "", 0},
		{"..\\bad.xsh", "", 0},
		{"/abs.xsh", "", 0},
		{"C:\\outside.xsh", "", 0},
		{"\\\\host\\share\\bad.xsh", "", 0},
		{"file:stream.xsh", "", 0},
		{"name\x00.xsh", "", 0},
		{strings.Repeat("a/", maxDepth) + "bad.xsh", "", 0},
		{"link", "ok.xsh", os.ModeSymlink},
		{"pipe.xsh", "", os.ModeNamedPipe},
		{"more.ZIP", "", 0},
		{"nested.XTS", "", 0},
		{"hidden.xsh", string(container(t, valid)), 0},
		{"big.xsh", strings.Repeat("x", maxSession+1), 0},
	} {
		t.Run(entry.name, func(t *testing.T) {
			bad := fixture(t, root, "bad.xts", container(t, valid, entry))
			reject(t, first, bad)
		})
	}
	zipData := container(t, valid)
	corrupt := bytes.Clone(zipData)
	central := bytes.Index(corrupt, []byte("PK\x01\x02"))
	corrupt[central+16] ^= 1 // central directory CRC
	for _, raw := range [][]byte{
		[]byte(session8), []byte("PK\x03\x04"), container(t, member{"not-a-session.txt", session7, 0}),
		zipData[:len(zipData)-1], corrupt,
	} {
		reject(t, first, fixture(t, root, "corrupt.xts", raw))
	}
	reject(t, first, fixture(t, root, "archive.xsh", zipData))
}

func TestZIPConflictingNames(t *testing.T) {
	root := t.TempDir()
	first := fixture(t, root, "first.xsh", []byte(session7))
	for _, tc := range []struct{ central, local string }{
		{"ok/a.xsh", "../a.xsh"},
		{"ok/a.xsh", "ok/b.xsh"},
		{"ok/a.txt", "../a.txt"},
	} {
		t.Run(tc.local, func(t *testing.T) {
			raw := container(t, member{tc.central, session8, 0}, member{"valid.xsh", session7, 0})
			// Only the local header changes. The central name, sizes and CRC stay valid.
			copy(raw[30:], tc.local)
			reject(t, first, fixture(t, root, "mismatch.xts", raw))
		})
	}
}

func TestZIPConflictingPayloadMetadata(t *testing.T) {
	const prefix = session7 + "User=test\nMethod=Agent\n"
	const full = prefix + "ProxyJump=other\n"
	// CreateRaw writes the checksum and sizes in the local header without
	// a trailing data descriptor.
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	dst, err := w.CreateRaw(&zip.FileHeader{
		Name: "route.xsh", Method: zip.Store, CRC32: crc32.ChecksumIEEE([]byte(full)),
		CompressedSize64: uint64(len(full)), UncompressedSize64: uint64(len(full)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Write([]byte(full)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	root := t.TempDir()
	rows, err := Read([]string{fixture(t, root, "valid.xts", raw)})
	if err != nil || len(rows) != 1 || rows[0].Problem != "" || !rows[0].HasRouteSettings || rows[0].Profile.Auth != "agent" {
		t.Fatal("expected the complete stored session to flag route settings")
	}

	first := fixture(t, root, "first.xsh", []byte(session8))
	for name, modify := range map[string]func([]byte){
		"local CRC":               func(b []byte) { b[14] ^= 1 },
		"local compressed size":   func(b []byte) { b[18] ^= 1 },
		"local uncompressed size": func(b []byte) { b[22] ^= 1 },
		"hidden jump": func(b []byte) {
			// The central directory describes a shorter, independently valid
			// session ending immediately before the route setting.
			central := b[bytes.Index(b, []byte("PK\x01\x02")):]
			binary.LittleEndian.PutUint32(central[16:], crc32.ChecksumIEEE([]byte(prefix)))
			binary.LittleEndian.PutUint32(central[20:], uint32(len(prefix)))
			binary.LittleEndian.PutUint32(central[24:], uint32(len(prefix)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := bytes.Clone(raw)
			modify(bad)
			reject(t, first, fixture(t, root, "conflict.xts", bad))
		})
	}
}

func TestZIPReparsePoint(t *testing.T) {
	root := t.TempDir()
	for _, creator := range []byte{11, 10, 0, 14} {
		for _, item := range []member{{"link.xsh", session7, 0}, {"link/", "", os.ModeDir}} {
			raw := container(t, item, member{"valid.xsh", session8, 0})
			central := bytes.Index(raw, []byte("PK\x01\x02"))
			raw[central+5] = creator
			attrs := raw[central+38:]
			binary.LittleEndian.PutUint32(attrs, 0x400|uint32(attrs[0]))
			reject(t, fixture(t, root, "reparse.xts", raw))
		}
	}
}

func TestZIPDirectoryBudget(t *testing.T) {
	raw := container(t, member{"a.xsh", session7, 0}, member{"b.xsh", session8, 0})
	le := binary.LittleEndian
	end := len(raw) - 22
	// A normal ZIP comment is outside the directory.
	le.PutUint16(raw[end+20:], 4)
	raw = append(raw, "note"...)
	if !validZIPDirectory(raw, 2) || validZIPDirectory(raw, 1) {
		t.Fatal("directory preflight ignored the remaining selection budget")
	}
	start := int(le.Uint32(raw[end+16:]))
	for name, modify := range map[string]func([]byte){
		"underreported count": func(b []byte) {
			le.PutUint16(b[end+8:], 1)
			le.PutUint16(b[end+10:], 1)
		},
		"truncated header": func(b []byte) { le.PutUint16(b[start+32:], 0xffff) },
		"local offset":     func(b []byte) { le.PutUint32(b[start+42:], uint32(start-1)) },
		"local length":     func(b []byte) { le.PutUint16(b[26:], 0xffff) },
		"local encryption": func(b []byte) { b[6] |= 1 },
		"local method":     func(b []byte) { b[8] ^= 1 },
		"directory size":   func(b []byte) { le.PutUint32(b[end+12:], 0xffffffff) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := bytes.Clone(raw)
			modify(bad)
			if validZIPDirectory(bad, maxEntries) {
				t.Fatal("invalid metadata passed preflight")
			}
		})
	}
}

func TestBatchLimits(t *testing.T) {
	dir := t.TempDir()
	block := strings.Repeat("a", maxSession)
	reject(t, fixture(t, dir, "large.xsh", []byte(block+"a")))
	many := make([]member, maxEntries+1)
	for i := range many {
		many[i] = member{"file.xsh", session7, 0}
	}
	reject(t, fixture(t, dir, "count.xts", container(t, many...)))
	// Small compressed input, with the same expansion budget shared across
	// separately selected archives and individual files.
	full := make([]member, maxTotal/maxSession)
	for i := range full {
		full[i] = member{"file.xsh", block, 0}
	}
	file := fixture(t, dir, "full.xts", container(t, full...))
	reject(t, file, fixture(t, dir, "more.xsh", []byte(session8)))
	// Enforce actual bytes even in the absence of size metadata.
	var b batch
	b.decoded = maxTotal - 1
	if b.session(strings.NewReader("ab"), "", "more.xsh", nil, nil) {
		t.Fatal("read past remaining decompression budget")
	}
}

func TestSourceSelection(t *testing.T) {
	dir := t.TempDir()
	reject(t)
	reject(t, "")
	reject(t, dir)
	reject(t, fixture(t, dir, "file.txt", []byte(session7)))
	reject(t, filepath.Join(dir, "missing.xsh"))
}

func TestRejectHardLinks(t *testing.T) {
	root := t.TempDir()
	file := fixture(t, root, "source.txt", []byte(session7))
	link := filepath.Join(root, "linked.xsh")
	if err := os.Link(file, link); err != nil {
		t.Skipf("hard link unavailable: %v", err)
	}
	reject(t, link)
	reject(t, root)
}

func TestRejectLinks(t *testing.T) {
	outside := t.TempDir()
	fixture(t, outside, "file.xsh", []byte(session8))
	dir := t.TempDir()
	fixture(t, dir, "ok.xsh", []byte(session7))
	link := filepath.Join(dir, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	reject(t, dir)
	reject(t, link)
	reject(t, filepath.Join(link, "file.xsh"))
}
