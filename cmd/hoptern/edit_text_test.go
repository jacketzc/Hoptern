package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileTextScanOffset(t *testing.T) {
	// End each marker on a reader buffer boundary. Even one more ReadRune
	// would fetch part of the trailing text and advance the file offset.
	const boundary = 8192
	tail := strings.Repeat("a", 64*1024)
	for _, tc := range []struct {
		name, marker string
		want         error
	}{
		{"shebang", "#!", errNotText},
		{"desktop entry", "[Desktop Entry]", errNotText},
		{"shortcut", "[InternetShortcut]", errNotText},
		{"ordinary text", "[InternetShortcuts]", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := filepath.Join(t.TempDir(), "input.txt")
			content := strings.Repeat(" ", boundary-len(tc.marker)) + tc.marker + tail
			if err := os.WriteFile(name, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := checkTextContent(t.Context(), f); !errors.Is(err, tc.want) {
				t.Fatalf("checkTextContent() = %v, want %v", err, tc.want)
			}
			offset, err := f.Seek(0, io.SeekCurrent)
			if err != nil {
				t.Fatal(err)
			}
			wantOffset := int64(boundary)
			if tc.want == nil {
				wantOffset = int64(len(content))
			}
			if offset != wantOffset {
				t.Fatalf("read offset = %d, want %d", offset, wantOffset)
			}
		})
	}
}

func TestFileTextLeadingWhitespace(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          error
	}{
		{"shortcut after 512 spaces", strings.Repeat(" ", 512) + "[InternetShortcut]", errNotText},
		{"desktop entry crossing reader boundary", strings.Repeat(" ", 4092) + "[Desktop Entry]", errNotText},
		{"shebang after BOM and whitespace", "\ufeff\r\n\t  #!/bin/sh", errNotText},
		{"shortcut after BOM and Unicode whitespace", "\ufeff" + strings.Repeat("\u3000", 4096) + "[InTeRnEtShOrTcUt]", errNotText},
		{"indented text", strings.Repeat(" ", 4092) + "[InternetShortcuts]\n#! quoted text", nil},
		{"indented Unicode text", "\ufeff\r\n\t中文", nil},
		{"empty", "", nil},
		{"whitespace only", "\ufeff" + strings.Repeat(" \t\r\n", 4096), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := filepath.Join(t.TempDir(), "中文 文件.txt")
			if err := os.WriteFile(name, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			if err := checkTextFile(t.Context(), name); !errors.Is(err, tc.want) {
				t.Fatalf("checkTextFile() = %v, want %v", err, tc.want)
			}
		})
	}
}
