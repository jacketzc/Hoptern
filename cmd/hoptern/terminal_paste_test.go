package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTerminalPastePaths(t *testing.T) {
	for _, local := range []bool{false, true} {
		t.Run(map[bool]string{true: "local", false: "ssh"}[local], func(t *testing.T) {
			a, w := terminalFixture(t)
			a.data.Settings.RightPaste = true
			var p inputProbe
			if local {
				// Keep arbitrary clipboard data out of an actual shell.
				p = attachProbe(t, a, w, true, nil)
			} else {
				p = nativeInputProbe(t, a, w, false)
			}
			w.SetClipboard("ordinary")
			w.Key(ui.Ctrl|ui.Shift, ui.KeyV)
			if a.modal.Peek() || p.delta(t) != "ordinary" {
				t.Fatal("single-line paste")
			}
			w.SetClipboard("one\r\ntwo\x1b\n")
			w.PressButton(p.view.Bounds().Center(), 1, 1)
			w.ReleaseButton(p.view.Bounds().Center(), 1)
			w.Frame()
			if !w.Focused("Cancel") || !w.HasText("⟨ESC⟩") || p.delta(t) != "" {
				t.Fatal("right-click guard")
			}
			w.KeyPress(0, ui.KeyEscape)
			w.KeyRepeat(0, ui.KeyEscape)
			w.KeyRelease(0, ui.KeyEscape)
			w.Frame()
			if !w.Focused("Terminal") || p.delta(t) != "" {
				t.Fatal("cancel leaked input or lost focus")
			}

			// Compare the receiver with the same terminal's own encoding
			// (bracketed paste, CR conversion and control filtering).
			text := strings.Repeat("word", 5000) + "\t \r\nnext \t\n\r\n"
			for _, trim := range []bool{false, true} {
				expected := text
				if trim {
					expected = strings.TrimRight(text, "\r\n")
				}
				p.term.Paste(expected)
				control := p.delta(t)
				w.SetClipboard(text)
				w.Key(ui.Ctrl|ui.Shift, ui.KeyV)
				w.Frame()
				if !w.HasText("Preview truncated") || !w.Focused("Cancel") {
					t.Fatal("large keyboard paste unguarded")
				}
				w.SetClipboard("changed")
				if trim {
					w.Key(ui.Shift, ui.KeyTab)
					w.Key(0, ui.KeySpace)
					w.Key(0, ui.KeyTab)
				}
				w.Key(0, ui.KeyRight)
				w.KeyPress(0, ui.KeyEnter)
				w.KeyRepeat(0, ui.KeyEnter)
				w.Type("\r")
				w.KeyRelease(0, ui.KeyEnter)
				if len(control) < 20000 || p.delta(t) != control {
					t.Fatal("unexpected paste bytes or leaked Enter")
				}
			}
		})
	}
}

func TestTerminalPasteInvalidation(t *testing.T) {
	a, w := terminalFixture(t)
	first := attachProbe(t, a, w, false, nil)
	second := attachProbe(t, a, w, false, nil)
	show := func() {
		t.Helper()
		w.SetClipboard("guarded\n")
		if !w.Command("paste") {
			t.Fatal("paste unavailable")
		}
		w.Frame()
		if !a.modal.Peek() {
			t.Fatal("expected preview")
		}
	}
	show()
	a.current.Set(first.tab)
	w.Frame()
	w.Frame()
	if a.modal.Peek() || first.delta(t) != "" || second.delta(t) != "" {
		t.Fatal("preview survived target change")
	}
	first.view.Focus()
	show()
	replacement := attachProbe(t, a, w, false, first.tab)
	if a.modal.Peek() || second.delta(t) != "" || replacement.delta(t) != "" {
		t.Fatal("preview survived reconnect")
	}
	show()
	a.closeTab(replacement.tab)
	w.Frame()
	w.Frame()
	if a.modal.Peek() || second.delta(t) != "" {
		t.Fatal("preview survived target close")
	}
}

func TestTerminalCtrlW(t *testing.T) {
	a, w := terminalFixture(t)
	first := attachProbe(t, a, w, true, nil)
	second := attachProbe(t, a, w, false, nil)
	w.Key(ui.Ctrl, ui.KeyW)
	if second.delta(t) != "\x17" {
		t.Fatal("default Ctrl+W did not reach terminal")
	}
	a.data.Settings.CloseWithCtrlW = true
	a.save()
	w.Frame()
	w.Compose("zhong", 5)
	w.Key(ui.Ctrl, ui.KeyW)
	w.Compose("", 0)
	if a.current.Peek() != second.tab {
		t.Fatal("Ctrl+W closed during composition")
	}
	w.KeyPress(ui.Ctrl, ui.KeyW)
	w.KeyRepeat(ui.Ctrl, ui.KeyW)
	w.KeyRelease(ui.Ctrl, ui.KeyW)
	if a.current.Peek() != first.tab || first.delta(t) != "" {
		t.Fatal("close press reached sibling")
	}
}
