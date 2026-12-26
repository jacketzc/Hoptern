package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPastePreviewControls(t *testing.T) {
	if needsPastePreview("plain 中文 😀") {
		t.Fatal("ordinary single line was guarded")
	}
	if !needsPastePreview("\x9b") || !strings.Contains(previewPaste("\x9b").body, "⟨0x9B⟩") {
		t.Fatal("raw C1 byte not made visible")
	}
	for _, r := range "\r\n\t\x1b\x00\x07\x7f\u0085\u2028\u202e" {
		if !pasteControl(r) {
			t.Fatalf("unguarded control U+%04X", r)
		}
	}
	for _, tc := range []struct {
		text     string
		lines    int
		trailing bool
	}{
		{"a\r\nb", 2, false}, {"a\rb\nc\r\n", 3, true},
		{"\n", 1, true}, {"\r\n\r\n", 2, true}, {"a\n\nb", 3, false},
		{"\x1b[31m", 1, false}, {"a\r\n ", 2, false},
	} {
		p := previewPaste(tc.text)
		if p.lines != tc.lines || p.trailing != tc.trailing || p.omitted || strings.Count(p.body, "│") != tc.lines {
			t.Fatal("incorrect line metadata")
		}
	}
	p := previewPaste("中文\t\r\n\x1b\x00\x7f\u0085\u202e")
	if p.body != "  1 │ 中文⟨TAB⟩⟨CR⟩⟨LF⟩\n  2 │ ⟨ESC⟩⟨U+0000⟩⟨U+007F⟩⟨U+0085⟩⟨U+202E⟩" {
		t.Fatal("control text not made visible")
	}
}

func TestPastePreviewBoundedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		text  string
		lines int
	}{
		{strings.Repeat("中文", pastePreviewBytes) + "\n", 1},
		{strings.Repeat("\r\n", 10000) + "end", 10001},
		{strings.Repeat("\x1b", pastePreviewBytes), 1},
	} {
		p := previewPaste(tc.text)
		if !p.omitted || p.lines != tc.lines || len(p.body) > pastePreviewBytes+32 ||
			strings.Count(p.body, "│") > pastePreviewLines || !utf8.ValidString(p.body) {
			t.Fatal("incorrect rendering bound or metadata")
		}
		if pastePayload(tc.text, false) != tc.text {
			t.Fatal("preview truncated original payload")
		}
	}
	base := " \ta\r\n\nb\t  "
	if pastePayload(base+"\n\r\r\n", true) != base || pastePayload(base, true) != base || pastePayload("\r\n", true) != "" {
		t.Fatal("trim must remove only final CR and LF")
	}
}
