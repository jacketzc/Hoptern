package main

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	pastePreviewBytes = 16 << 10
	pastePreviewLines = 256
)

type pastePreview struct {
	body              string
	lines             int
	trailing, omitted bool
}

func pasteControl(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029'
}

func needsPastePreview(text string) bool {
	return strings.IndexFunc(text, pasteControl) >= 0 || !utf8.ValidString(text)
}

func pastePayload(text string, trim bool) string {
	if trim {
		return strings.TrimRight(text, "\r\n")
	}
	return text
}

// Count the entire snapshot, even when only a prefix is displayed. A CRLF
// terminates one line. A final terminator doesn't create an extra empty row.
func previewPaste(text string) pastePreview {
	p := pastePreview{trailing: strings.HasSuffix(text, "\r") || strings.HasSuffix(text, "\n")}
	p.lines = strings.Count(text, "\r") + strings.Count(text, "\n") - strings.Count(text, "\r\n")
	if text != "" && !p.trailing {
		p.lines++
	}
	var out strings.Builder
	line := 1
	start := true
	for len(text) > 0 {
		if line > pastePreviewLines || out.Len() >= pastePreviewBytes {
			p.omitted = true
			break
		}
		if start {
			fmt.Fprintf(&out, "%3d │ ", line)
			start = false
		}
		r, n := utf8.DecodeRuneInString(text)
		if r == utf8.RuneError && n == 1 {
			fmt.Fprintf(&out, "⟨0x%02X⟩", text[0])
			text = text[1:]
			continue
		}
		text = text[n:]
		switch r {
		case '\r', '\n':
			if r == '\r' {
				out.WriteString("⟨CR⟩")
				if strings.HasPrefix(text, "\n") {
					text = text[1:]
					out.WriteString("⟨LF⟩")
				}
			} else {
				out.WriteString("⟨LF⟩")
			}
			if text != "" {
				out.WriteByte('\n')
			}
			line++
			start = true
		case '\t':
			out.WriteString("⟨TAB⟩")
		case '\x1b':
			out.WriteString("⟨ESC⟩")
		default:
			if pasteControl(r) {
				fmt.Fprintf(&out, "⟨U+%04X⟩", r)
			} else {
				out.WriteRune(r)
			}
		}
	}
	p.body = out.String()
	return p
}
