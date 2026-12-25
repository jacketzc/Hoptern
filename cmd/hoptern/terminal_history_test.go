package main

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestTerminalHistoryValues(t *testing.T) {
	for _, n := range []int{1, 5, 10, 20, 50, 100, 101, 200, 500} {
		if got, ok := parseHistoryMiB(strconv.Itoa(n)); !ok || got != n {
			t.Errorf("refused %d MiB", n)
		}
	}
	for _, raw := range []string{"0", "501", "-1", "", "+5", " ", "3.5", "test", "0x10", "18446744073709551616"} {
		if _, ok := parseHistoryMiB(raw); ok {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestTerminalHistoryPreferences(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	original := p.term
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	edit := func(raw string) {
		t.Helper()
		if err := w.Focus("Scrollback (MiB)"); err != nil {
			t.Fatal(err)
		}
		w.Key(ui.Ctrl, ui.KeyA)
		w.Type(raw)
		w.Frame()
	}
	a.settings()
	w.Frame()
	click("Terminal")
	const checkbox = "Copy selection with Enter or Shift+Enter"
	toggle := func() {
		t.Helper()
		if err := w.Focus(checkbox); err != nil {
			t.Fatal(err)
		}
		w.Key(0, ui.KeySpace)
		w.Frame()
	}
	if !w.Checked(checkbox) || a.data.Settings.HistoryMiB != 10 {
		t.Fatal("terminal defaults")
	}
	edit("501")
	click("Apply")
	if !a.modal.Peek() || a.data.Settings.HistoryMiB != 10 {
		t.Fatal("invalid value applied")
	}
	edit("100")
	if w.HasText("substantial memory") {
		t.Fatal("warning at 100 MiB")
	}
	edit("101")
	if !w.HasText("substantial memory") {
		t.Fatal("warning missing above 100 MiB")
	}
	toggle()
	click("Apply")
	w.Frame()
	if a.modal.Peek() || a.data.Settings.EnterCopy || a.data.Settings.HistoryMiB != 101 || p.term != original {
		t.Fatal("live settings")
	}
	p.drag(t, w, 0)
	w.Key(0, ui.KeyEnter)
	if p.delta(t) != "\r" || w.Clipboard() != "" {
		t.Fatal("disabled Enter copy")
	}
	a.settings()
	w.Frame()
	click("Terminal")
	toggle()
	click("Apply")
	w.Frame()
	p.drag(t, w, 0)
	w.Key(0, ui.KeyEnter)
	if p.delta(t) != "" || w.Clipboard() != selectionSample || p.term != original {
		t.Fatal("re-enabled Enter copy")
	}
}

func TestTerminalHistoryReconnect(t *testing.T) {
	a, w := terminalFixture(t)
	first := attachProbe(t, a, w, false, nil)
	old := attachProbe(t, a, w, true, nil)
	a.data.Settings.HistoryMiB = 1
	a.preferences()
	replacement := attachProbe(t, a, w, true, old.tab)
	fresh := attachProbe(t, a, w, false, nil)
	const lines = 4000
	output := []byte("first-marker\r\n" + strings.Repeat("filler\r\n", lines) + "last-marker\r\n" + strings.Repeat("filler\r\n", 80))
	for _, p := range []inputProbe{first, replacement, fresh} {
		p.term.Feed(output)
		v := p.term.Viewport()
		p.term.ScrollToRow(0)
		if p.term.Viewport().Top != 0 || v.Total <= v.Rows {
			t.Fatal("history did not scroll")
		}
		if len(exactRows(p.term, "last-marker")) != 1 {
			t.Fatal("cannot search retained history")
		}
		p.term.ScrollToBottom()
		if !p.term.Viewport().AtBottom {
			t.Fatal("scroll to bottom")
		}
	}
	big, small, newRows := first.term.Viewport().Total, replacement.term.Viewport().Total, fresh.term.Viewport().Total
	t.Logf("retained rows original=%d reconnected=%d new=%d", big, small, newRows)
	if big < lines || small >= big || newRows >= big || len(exactRows(first.term, "first-marker")) != 1 || len(exactRows(replacement.term, "first-marker")) != 0 {
		t.Fatal("budget did not follow terminal lifetime")
	}
	a.closeTab(replacement.tab)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if old.term.Viewport().Total == 0 && replacement.term.Viewport().Total == 0 {
			return
		}
	}
	t.Fatal("closed terminal retained VT history")
}
