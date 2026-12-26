package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
