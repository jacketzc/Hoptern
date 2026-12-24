package main

import (
	"bufio"
	"context"
	"net"
	"os"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/localpty"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// Check the pinned adapter even on builders without the native VT library.
func TestTerminalMyGoContract(t *testing.T) {
	typ := reflect.TypeFor[terminal.Terminal]()
	view, ok := typ.FieldByName("v")
	if !ok || view.Type.Kind() != reflect.Pointer || !view.Type.Implements(reflect.TypeFor[terminalClient]()) {
		t.Fatal("review MyGo's mounted text client")
	}
	lock, ok := typ.FieldByName("mu")
	if !ok || lock.Type != reflect.TypeFor[sync.Mutex]() {
		t.Fatal("review MyGo's VT synchronization")
	}
	vt, ok := typ.FieldByName("term")
	if !ok || vt.Type.Kind() != reflect.Pointer || !vt.Type.Implements(reflect.TypeFor[interface{ SelectionText() (string, bool) }]()) {
		t.Fatal("review MyGo's VT selection access")
	}
	set, ok := vt.Type.MethodByName("SetSelection")
	if !ok || set.Type.NumIn() != 2 || set.Type.In(1).Kind() != reflect.Pointer || set.Type.NumOut() != 0 {
		t.Fatal("review MyGo's selection clearing")
	}
}

type inputProbe struct {
	*tab
	peer   net.Conn
	reader *bufio.Reader
}

func terminalFixture(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	return fixtureWindow(t)
}

func attachProbe(t *testing.T, a *app, w *ui.Tester, local bool, old *tab) inputProbe {
	t.Helper()
	tab, ctx := a.newTab(profile.Profile{ID: "fixture", Name: "fixture"}, old)
	if local {
		tab.local = &localConfig{}
	}
	conn, peer := net.Pipe()
	t.Cleanup(func() { peer.Close() })
	a.attach(ctx, tab, findTestStream{conn})
	return readyInputProbe(t, w, tab, peer)
}

// Keep the synthetic screen stable across ConPTY resizes. Mirror successful
// writes to the observer, keeping the test-only fence out of the shell.
type localInputMeter struct {
	findTestStream
	shell *localpty.Shell
}

func (m localInputMeter) Write(b []byte) (int, error) {
	if len(b) != 1 || b[0] != 0 {
		if n, err := m.shell.Write(b); err != nil || n != len(b) {
			return n, err
		}
	}
	return m.Conn.Write(b)
}

func nativeInputProbe(t *testing.T, a *app, w *ui.Tester, local bool) inputProbe {
	t.Helper()
	conn, peer := net.Pipe()
	t.Cleanup(func() { peer.Close(); conn.Close() })
	if local {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("ENV", "")
		t.Setenv("HISTFILE", os.DevNull)
		var args []string
		if runtime.GOOS == "windows" {
			args = []string{"/D", "/Q"}
		}
		sh, err := localpty.StartArgs(testShell(), args, home, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sh.Close() })
		tab, ctx := a.newTab(profile.Profile{}, nil)
		tab.local = &localConfig{path: testShell(), dir: home}
		a.attach(ctx, tab, localInputMeter{findTestStream{conn}, sh})
		return readyInputProbe(t, w, tab, peer)
	}
	p := mixedPeerInput(t, conn)
	tab, ctx := a.newTab(p, nil)
	tab.actual = destination(a.data, p)
	r, err := a.ssh.Reserve(ctx, tab.actual, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	tab.generation = r.Generation
	sh, err := r.Open("", func(context.Context, string, string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	a.attach(ctx, tab, sh)
	return readyInputProbe(t, w, tab, peer)
}

func readyInputProbe(t *testing.T, w *ui.Tester, tab *tab, peer net.Conn) inputProbe {
	t.Helper()
	w.Frame()
	w.Frame()
	if tab.term == nil || !w.Focused("Terminal") {
		t.Fatal("terminal not ready")
	}
	return inputProbe{tab, peer, bufio.NewReader(peer)}
}

// A marker through the terminal's own input queue fences all earlier writes.
// No sleep, timing-based assertion of silence or logging of terminal contents.
func (p inputProbe) delta(t *testing.T) string {
	t.Helper()
	p.term.Send([]byte{0})
	if err := p.peer.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	b, err := p.reader.ReadString(0)
	if err != nil {
		t.Fatal(err)
	}
	return b[:len(b)-1]
}

const selectionSample = "copy-me"

func (p inputProbe) drag(t *testing.T, w *ui.Tester, mods ui.Modifiers) {
	t.Helper()
	p.term.Feed([]byte("\x1b[H\x1b[2J" + selectionSample))
	w.Frame()
	w.Advance(time.Second)
	r := p.view.Bounds()
	height, top, ok := p.term.RowMetrics()
	if !ok {
		t.Fatal("missing grid metrics")
	}
	start := ui.Point{X: r.X + 2, Y: r.Y + top + height/2}
	end := ui.Point{X: r.X + r.W/3, Y: start.Y}
	w.HoldModifiers(mods)
	w.Press(start, mods)
	w.MoveTo(end)
	w.Release(end)
	w.HoldModifiers(0)
}

func TestTerminalEnterCopy(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		local      bool
		mods       ui.Modifiers
	}{
		{"ssh", "\x1b[>11u", false, 0},
		{"local", "\x1b[?9001h", true, ui.Shift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, w := terminalFixture(t)
			p := nativeInputProbe(t, a, w, tc.local)
			if runtime.GOOS != "windows" {
				tc.mode = "\x1b[>11u"
			}
			p.term.Feed([]byte(tc.mode))
			w.KeyPress(0, ui.KeyEnter)
			down := p.delta(t)
			w.KeyRelease(0, ui.KeyEnter)
			up := p.delta(t)
			if down == "" || up == "" {
				t.Fatalf("press/release control %d/%d bytes", len(down), len(up))
			}
			p.drag(t, w, tc.mods)
			if d := p.delta(t); d != "" {
				t.Fatalf("unexpected pre-copy input %d bytes", len(d))
			}
			w.KeyPress(0, ui.KeyEnter)
			if w.Clipboard() != selectionSample {
				t.Fatal("selection not copied exactly")
			}
			press := p.delta(t)
			w.Type("\r")
			for range 4 {
				w.KeyRepeat(0, ui.KeyEnter)
				w.Type("\r")
			}
			repeat := p.delta(t)
			w.KeyRelease(0, ui.KeyEnter)
			release := p.delta(t)
			w.Key(0, ui.KeyEnter)
			next := p.delta(t)
			t.Logf("receiver bytes press=%d text+repeats=%d release=%d next=%d (control %d+%d)", len(press), len(repeat), len(release), len(next), len(down), len(up))
			if press+repeat+release != "" || next != down+up {
				t.Fatal("copy leaked input or next Enter changed")
			}
		})
	}
}

func TestTerminalEnterFocus(t *testing.T) {
	a, w := terminalFixture(t)
	other := attachProbe(t, a, w, false, nil)
	p := attachProbe(t, a, w, true, nil)
	for _, probe := range []inputProbe{p, other} {
		probe.term.Feed([]byte("\x1b[>11u"))
	}
	w.Key(0, ui.KeyEnter)
	control := p.delta(t)
	p.drag(t, w, 0)
	w.KeyPress(0, ui.KeyEnter)
	w.KeyPress(ui.Ctrl, ui.KeyTab)
	w.Frame()
	w.Frame()
	if a.current.Peek() != other.tab || !w.Focused("Terminal") || w.Clipboard() != selectionSample {
		t.Fatal("terminal switch")
	}
	w.Type("\r")
	w.KeyRepeat(ui.Shift, ui.KeyEnter)
	w.KeyRelease(ui.Shift, ui.KeyEnter)
	if p.delta(t) != "" || other.delta(t) != "" {
		t.Fatal("held Enter leaked across tabs")
	}
	w.KeyRelease(ui.Ctrl, ui.KeyTab)
	other.delta(t)
	w.Key(0, ui.KeyEnter)
	if d := other.delta(t); d != control || d == "" {
		t.Fatal("next independent Enter changed")
	}
	other.drag(t, w, 0)
	w.KeyPress(0, ui.KeyEnter)
	w.SetFocused(false)
	w.SetFocused(true)
	w.KeyRepeat(0, ui.KeyEnter)
	w.Type("\n")
	if other.delta(t) != "" {
		t.Fatal("held Enter leaked after focus loss")
	}
	// No key-up arrived while away.
	w.Key(0, ui.KeyEnter)
	if other.delta(t) != control {
		t.Fatal("lost release swallowed independent Enter")
	}
}

func TestTerminalEnterClipboard(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	p.term.Feed([]byte("\x1b[>11u"))
	p.drag(t, w, 0)
	w.FailClipboard(os.ErrPermission)
	w.KeyPress(0, ui.KeyEnter)
	w.KeyRepeat(0, ui.KeyEnter)
	w.Type("\r")
	w.KeyRelease(0, ui.KeyEnter)
	w.Frame()
	if p.delta(t) != "" || w.Clipboard() != "" || a.notice.Peek().kind != failed || a.notice.Peek().text != "Could not write to the clipboard" {
		t.Fatal("clipboard failure must be visible and consume Enter")
	}
	w.FailClipboard(nil)
	w.Key(0, ui.KeyEnter)
	if w.Clipboard() != selectionSample || p.delta(t) != "" {
		t.Fatal("selection not available for retry")
	}
	if w.Command("copy") {
		t.Fatal("successful copy left selection")
	}
}

func TestTerminalEnterKeypad(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	p.term.Feed([]byte("\x1b[>11u"))
	w.Key(0, ui.KeyEnter)
	control := p.delta(t)
	p.drag(t, w, ui.Shift)
	// Tester sends code-only events for keys outside its logical-key API.
	if !w.CodeDown(0, ui.CodeNumpadEnter) || w.Clipboard() != selectionSample {
		t.Fatal("keypad copy")
	}
	w.Type("\r")
	w.Key(0, ui.KeyEnter)
	if p.delta(t) != control || control == "" {
		t.Fatal("independent main Enter while keypad held")
	}
	if !w.CodeUp(0, ui.CodeNumpadEnter) || p.delta(t) != "" {
		t.Fatal("keypad release")
	}
}

func TestTerminalEnterOtherPaths(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	p.term.Feed([]byte("\x1b[?1049h\x1b[?1000h\x1b[?1006h"))
	p.drag(t, w, 0)
	if p.delta(t) == "" {
		t.Fatal("application did not receive mouse")
	}
	w.Key(0, ui.KeyEnter)
	if p.delta(t) != "\r" || w.Clipboard() != "" {
		t.Fatal("application selection treated as local")
	}
	a.data.Settings.CopySelection = true
	a.preferences()
	p.drag(t, w, ui.Shift)
	if w.Clipboard() != selectionSample {
		t.Fatal("copy on selection")
	}
	w.SetClipboard("")
	w.Key(0, ui.KeyEnter)
	if p.delta(t) != "" || w.Clipboard() != selectionSample {
		t.Fatal("Shift selection with mouse tracking")
	}
	a.data.Settings.CopySelection = false
	a.data.Settings.RightPaste = true
	a.preferences()
	w.Frame()
	p.term.Feed([]byte("\x1b[?1000l\x1b[?1006l\x1b[?1049l\x1b[>11u"))
	for _, mods := range []ui.Modifiers{ui.Shift, ui.Ctrl, ui.Alt} {
		w.Key(mods, ui.KeyEnter)
		baseline := p.delta(t)
		p.drag(t, w, 0)
		w.SetClipboard("")
		w.Key(mods, ui.KeyEnter)
		if d := p.delta(t); d != baseline || d == "" || w.Clipboard() != "" {
			t.Fatal("modified Enter changed", mods)
		}
	}
	p.term.Feed([]byte("\x1b[<u"))
	p.drag(t, w, 0)
	w.Key(ui.Ctrl|ui.Shift, ui.KeyC)
	if w.Clipboard() != selectionSample {
		t.Fatal("copy shortcut")
	}
	p.delta(t)
	w.SetClipboard("paste")
	w.PressButton(p.view.Bounds().Center(), 1, 1)
	w.ReleaseButton(p.view.Bounds().Center(), 1)
	w.Frame()
	if p.delta(t) != "paste" {
		t.Fatal("right click paste")
	}
}

func TestTerminalEnterCompositionAndFind(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	p.drag(t, w, 0)
	// Compare an IME candidate key to the existing terminal behavior,
	// including platforms that filter it before dispatch.
	a.data.Settings.EnterCopy = false
	w.Compose("zhong", 5)
	w.Key(0, ui.KeyEnter)
	baseline := p.delta(t)
	w.Compose("", 0)
	a.data.Settings.EnterCopy = true
	p.drag(t, w, 0)
	w.Compose("zhong", 5)
	w.Key(0, ui.KeyEnter)
	if p.delta(t) != baseline || w.Clipboard() != "" {
		t.Fatal("IME candidate Enter changed")
	}
	w.Type("中")
	if w.Clipboard() != "" || p.delta(t) != "中" {
		t.Fatal("IME commit changed")
	}
	p.drag(t, w, 0)
	w.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	w.Frame()
	w.Frame()
	if !w.Focused("Find in terminal") {
		t.Fatal("find focus")
	}
	w.Type("copy")
	w.Key(0, ui.KeyEnter)
	if !p.find.Peek() || w.Clipboard() != "" || p.delta(t) != "" {
		t.Fatal("find Enter")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	a.quickDialog()
	w.Frame()
	w.Type("ssh://tester@127.0.0.1:2222")
	w.Key(0, ui.KeyEnter)
	w.Frame()
	if !w.HasText("Connect once") || w.Clipboard() != "" || p.delta(t) != "" {
		t.Fatal("modal Enter")
	}
}
