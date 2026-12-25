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
	"unsafe"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/localpty"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// Check the pinned adapter even on builders without the native VT library.
func TestTerminalMyGoContract(t *testing.T) {
	typ := reflect.TypeFor[terminal.Terminal]()
	lock, ok := typ.FieldByName("mu")
	if !ok || lock.Type != reflect.TypeFor[sync.Mutex]() {
		t.Fatal("review MyGo's VT synchronization")
	}
	vt, ok := typ.FieldByName("term")
	if !ok || vt.Type.Kind() != reflect.Pointer || !vt.Type.Implements(reflect.TypeFor[interface{ SelectionText() (string, bool) }]()) {
		t.Fatal("review MyGo's VT selection access")
	}
	h, ok := vt.Type.Elem().FieldByName("h")
	if !ok || h.Type.Kind() != reflect.Uintptr {
		t.Fatal("review VT handle")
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

func (p inputProbe) beginDrag(t *testing.T, w *ui.Tester, mods ui.Modifiers) ui.Point {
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
	return end
}

func (p inputProbe) drag(t *testing.T, w *ui.Tester, mods ui.Modifiers) {
	t.Helper()
	w.Release(p.beginDrag(t, w, mods))
	w.HoldModifiers(0)
}

func TestTerminalEnterShiftCopy(t *testing.T) {
	for _, tc := range []struct {
		name, mode               string
		dragMods                 ui.Modifiers
		local, mouseDown, keypad bool
	}{
		{"SSH ordinary", "\x1b[>4;2m", 0, false, false, false},
		{"local ordinary", "\x1b[>11u", 0, true, false, false},
		{"local ordinary keypad", "\x1b[>11u", 0, true, false, true},
		{"SSH", "\x1b[>4;2m", ui.Shift, false, false, false},
		{"SSH drag", "\x1b[>4;2m\x1b[?1000h\x1b[?1006h", ui.Shift, false, true, false},
		{"local keypad", "\x1b[>11u", ui.Shift, true, false, true},
		{"local drag", "\x1b[>11u", ui.Shift, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, w := terminalFixture(t)
			p := nativeInputProbe(t, a, w, tc.local)
			if tc.local && runtime.GOOS == "windows" {
				tc.mode = "\x1b[?9001h"
			}
			p.term.Feed([]byte(tc.mode))
			w.Key(0, ui.KeyEnter)
			control := p.delta(t)
			end := p.beginDrag(t, w, tc.dragMods)
			if !tc.mouseDown {
				w.Release(end)
			}
			w.HoldModifiers(ui.Shift)
			if p.delta(t) != "" || control == "" {
				t.Fatal("invalid control or local drag")
			}
			if tc.keypad {
				w.CodeDown(ui.Shift, ui.CodeNumpadEnter)
			} else {
				w.KeyPress(ui.Shift, ui.KeyEnter)
			}
			press := p.delta(t)
			w.Type("\r")
			if !tc.keypad {
				w.KeyRepeat(ui.Shift, ui.KeyEnter)
			}
			repeat := p.delta(t)
			upMods := ui.Shift
			if tc.mouseDown {
				w.Release(end)
				w.HoldModifiers(0)
				upMods = 0
			}
			if tc.keypad {
				w.CodeUp(upMods, ui.CodeNumpadEnter)
			} else {
				w.KeyRelease(upMods, ui.KeyEnter)
			}
			w.HoldModifiers(0)
			release := p.delta(t)
			copied := w.Clipboard() == selectionSample
			w.Key(0, ui.KeyEnter)
			next := p.delta(t)
			t.Logf("Shift+Enter receiver bytes press=%d repeat=%d release=%d next=%d control=%d", len(press), len(repeat), len(release), len(next), len(control))
			if !copied || press+repeat+release != "" || next != control {
				t.Fatal("Shift+Enter did not isolate copy from terminal input")
			}
		})
	}
}

func TestTerminalEnterShiftWithoutDrag(t *testing.T) {
	for _, name := range []string{"click", "scrollbar click", "scrollbar drag"} {
		t.Run(name, func(t *testing.T) {
			a, w := terminalFixture(t)
			p := attachProbe(t, a, w, false, nil)
			p.term.Feed([]byte("\x1b[>4;2m"))
			for i := 0; i < 100; i++ {
				p.term.Feed([]byte("line\r\n"))
			}
			w.Key(ui.Shift, ui.KeyEnter)
			control := p.delta(t)
			p.drag(t, w, 0)
			if vp := p.term.Viewport(); vp.Total <= vp.Rows || control == "" {
				t.Fatal("missing scrollback or Shift+Enter control")
			}
			r := p.view.Bounds()
			pt := ui.Point{X: r.X + r.W - 3, Y: r.Y + r.H - 5}
			if name == "click" {
				pt = r.Center()
			}
			w.HoldModifiers(ui.Shift)
			w.Press(pt, ui.Shift)
			if name == "scrollbar drag" {
				pt.Y -= r.H / 3
				w.MoveTo(pt)
				if p.term.Viewport().AtBottom {
					t.Fatal("scrollbar did not move")
				}
			}
			w.Release(pt)
			selected, ok := terminalSelection(p.term, nil)
			if !ok || selected == "" {
				t.Fatal("missing current selection")
			}
			w.Key(ui.Shift, ui.KeyEnter)
			if p.delta(t) != "" || w.Clipboard() != selected {
				t.Fatal("Shift+Enter did not copy the current selection")
			}
			w.Key(ui.Shift, ui.KeyEnter)
			if p.delta(t) != control {
				t.Fatal("Shift+Enter intercepted after clearing selection")
			}
		})
	}
}

func TestTerminalEnterShiftReleased(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	p.term.Feed([]byte("\x1b[>4;2m"))
	w.Key(ui.Shift, ui.KeyEnter)
	control := p.delta(t)
	if control != "\x1b[27;2;13~" {
		t.Fatal("expected modifyOtherKeys encoding for standalone Shift+Enter")
	}
	// Releasing and pressing Shift again keeps the selection eligible.
	p.drag(t, w, ui.Shift)
	w.HoldModifiers(ui.Shift)
	w.Key(ui.Shift, ui.KeyEnter)
	if p.delta(t) != "" || w.Clipboard() != selectionSample {
		t.Fatal("fresh Shift+Enter failed to copy")
	}
	w.SetClipboard("")
	w.HoldModifiers(0)
	a.data.Settings.EnterCopy = false
	w.Release(p.beginDrag(t, w, ui.Shift))
	w.Key(ui.Shift, ui.KeyEnter)
	if got := p.delta(t); got != control || w.Clipboard() != "" {
		t.Fatal("copy disabled but Shift+Enter intercepted")
	}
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

// MyGo beta.13 HeldKeys.LiftAll sends a normal KeyReleased when Windows
// enters a native menu loop. Dismissing the menu can return the same hold
// (WM_KEYDOWN bit 30) or the menu can have taken the physical up.
func TestTerminalEnterMenuLift(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		local, focus, resume bool
	}{
		{"SSH resume", false, false, true},
		{"local resume after blur", true, true, true},
		{"released in menu", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, w := terminalFixture(t)
			p := nativeInputProbe(t, a, w, tc.local)
			mode := "\x1b[>11u"
			if tc.local && runtime.GOOS == "windows" {
				mode = "\x1b[?9001h"
			}
			p.term.Feed([]byte(mode))
			w.KeyPress(0, ui.KeyEnter)
			down := p.delta(t)
			w.KeyRelease(0, ui.KeyEnter)
			up := p.delta(t)
			p.drag(t, w, 0)
			w.KeyPress(0, ui.KeyEnter)
			if w.Clipboard() != selectionSample || down == "" || up == "" {
				t.Fatal("missing copy or key controls")
			}
			menu := true
			a.terminalEnter.inMenu = func() bool { return menu }
			w.KeyRelease(0, ui.KeyEnter) // LiftAll, still physically down
			menu = false
			lift := p.delta(t)
			if tc.focus {
				w.SetFocused(false)
				w.SetFocused(true)
			}
			var resumed, release string
			if tc.resume {
				w.KeyRepeat(0, ui.KeyEnter)
				w.Type("\r")
				w.KeyRepeat(ui.Shift, ui.KeyEnter)
				resumed = p.delta(t)
				w.KeyRelease(ui.Shift, ui.KeyEnter)
				release = p.delta(t)
			}
			w.Key(0, ui.KeyEnter)
			next := p.delta(t)
			t.Logf("receiver bytes press+lift=%d resumed=%d release=%d next=%d control=%d", len(lift), len(resumed), len(release), len(next), len(down+up))
			if lift+resumed+release != "" || next != down+up || a.terminalEnter.lifted != 0 {
				t.Fatal("menu leaked copy input or changed independent Enter")
			}
		})
	}
}

func TestTerminalEnterLiftControl(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	p.drag(t, w, 0)
	w.KeyPress(0, ui.KeyEnter)
	w.KeyRelease(0, ui.KeyEnter) // LiftAll
	if err := w.Focus("Close tab"); err != nil {
		t.Fatal(err)
	}
	w.KeyRepeat(0, ui.KeyEnter)
	w.KeyRelease(0, ui.KeyEnter)
	if len(a.tabs) != 1 || a.current.Peek() != p.tab {
		t.Fatal("resumed Enter closed the tab")
	}
	w.Key(0, ui.KeyEnter)
	if len(a.tabs) != 0 {
		t.Fatal("independent Enter did not close the tab")
	}
}

func TestTerminalEnterLiftState(t *testing.T) {
	for _, key := range []enterKey{mainEnter, keypadEnter} {
		k := enterKeys{held: key, text: key}
		other := (mainEnter | keypadEnter) &^ key
		if !k.takeKey(key, false, false) || k.text != 0 || k.held != 0 {
			t.Fatal("lift did not release UI state")
		}
		if k.takeKey(other, true, false) || k.takeKey(other, true, true) || k.takeKey(other, false, false) {
			t.Fatal("other Enter swallowed")
		}
		if !k.takeKey(key, true, true) || !k.takeKey(key, false, false) {
			t.Fatal("lost repeat or release after lift")
		}
		if k.takeKey(key, true, false) || k.takeKey(key, true, true) || k.takeKey(key, false, false) {
			t.Fatal("independent press or its repeat swallowed")
		}
		k.held = key
		if !k.takeKey(key, false, false) || !k.takeKey(key, false, false) || k.takeKey(key, true, true) {
			t.Fatal("physical up after blur must end a lifted gesture")
		}
		k.held = key
		k.inMenu = func() bool { return false }
		if !k.takeKey(key, false, false) || k.takeKey(key, true, true) {
			t.Fatal("a physical release outside the menu must not claim a later repeat")
		}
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

func TestTerminalEnterControlFocus(t *testing.T) {
	t.Run("close tab", func(t *testing.T) {
		a, w := terminalFixture(t)
		p := attachProbe(t, a, w, false, nil)
		p.drag(t, w, 0)
		w.KeyPress(0, ui.KeyEnter)
		if err := w.Focus("Close tab"); err != nil {
			t.Fatal(err)
		}
		w.KeyRepeat(0, ui.KeyEnter)
		w.SetFocused(false)
		w.SetFocused(true)
		a.terminalEnter.nativePress(28, true)
		w.KeyPress(0, ui.KeyEnter)
		w.Type("\r")
		w.KeyRelease(0, ui.KeyEnter)
		if len(a.tabs) != 1 || a.current.Peek() != p.tab {
			t.Fatal("copy repeat closed tab")
		}
		if a.terminalEnter.held != 0 || a.c.KeyDown(ui.KeyEnter) {
			t.Fatal("release in control left Enter down")
		}
		if p.delta(t) != "" {
			t.Fatal("copy reached shell")
		}
		w.Key(0, ui.KeyEnter)
		if len(a.tabs) != 0 {
			t.Fatal("independent Enter did not close tab")
		}
	})
	t.Run("find", func(t *testing.T) {
		a, w := terminalFixture(t)
		p := attachProbe(t, a, w, true, nil)
		p.drag(t, w, 0)
		w.KeyPress(0, ui.KeyEnter)
		p.find.Set(true)
		w.Frame()
		w.Frame()
		if !w.Focused("Find in terminal") {
			t.Fatal("find did not take focus")
		}
		w.Type("copy")
		p.term.Feed([]byte("\r\n" + selectionSample))
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline) && p.term.SearchStatus().Total != 2; {
			w.Frame()
			time.Sleep(time.Millisecond)
		}
		before := p.term.SearchStatus()
		if before.Total != 2 {
			t.Fatal("missing find results")
		}
		w.KeyRepeat(0, ui.KeyEnter)
		w.KeyRelease(0, ui.KeyEnter)
		if p.term.SearchStatus().Selected != before.Selected {
			t.Fatal("copy repeat advanced search")
		}
		w.Key(0, ui.KeyEnter)
		if p.term.SearchStatus().Selected == before.Selected || p.delta(t) != "" {
			t.Fatal("independent find Enter changed")
		}
	})
	t.Run("dialog", func(t *testing.T) {
		a, w := terminalFixture(t)
		p := attachProbe(t, a, w, false, nil)
		p.drag(t, w, 0)
		w.KeyPress(0, ui.KeyEnter)
		a.quickDialog()
		w.Frame()
		w.Type("ssh://tester@127.0.0.1:2222")
		w.KeyRepeat(0, ui.KeyEnter)
		w.KeyRelease(0, ui.KeyEnter)
		w.Frame()
		if w.HasText("Connect once") {
			t.Fatal("copy repeat submitted dialog")
		}
		w.Key(0, ui.KeyEnter)
		w.Frame()
		if !w.HasText("Connect once") || p.delta(t) != "" {
			t.Fatal("independent dialog Enter changed")
		}
	})
}

func TestTerminalEnterGTKFocus(t *testing.T) {
	for _, tc := range []struct {
		name          string
		held, wayland bool
	}{
		{"X11 held", true, false}, {"X11 released outside", false, false},
		{"Wayland held", true, true}, {"Wayland released outside", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, w := terminalFixture(t)
			p := attachProbe(t, a, w, false, nil)
			p.term.Feed([]byte("\x1b[>11u"))
			w.Key(0, ui.KeyEnter)
			control := p.delta(t)
			p.drag(t, w, 0)
			w.KeyPress(0, ui.KeyEnter)
			w.SetFocused(false)
			if tc.wayland {
				keys := []uint32{42}
				if tc.held {
					keys = append(keys, 28)
				}
				array := enterWLArray{size: uintptr(len(keys)) * 4, data: &keys[0]}
				a.terminalEnter.waylandEnter(&enterWLFocus{window: 17, keys: &array}, 17)
			}
			w.SetFocused(true)
			if !tc.wayland {
				event := enterXIDeviceEvent{window: 17, detail: 36}
				if tc.held {
					event.flags = 1 << 16
				}
				cookie := enterXCookie{enterXHeader: enterXHeader{kind: 35, extension: 42, eventType: 2}, data: &event}
				a.terminalEnter.x11Press(&cookie, 42, 17)
			}
			if tc.held {
				// GTK focus-out cleared MyGo's key tracker. Its first
				// resumed down therefore arrives with Repeat == false.
				w.KeyPress(0, ui.KeyEnter)
				w.Type("\r")
				w.KeyRepeat(0, ui.KeyEnter)
				w.KeyRelease(0, ui.KeyEnter)
			}
			held := p.delta(t)
			w.Key(0, ui.KeyEnter)
			next := p.delta(t)
			t.Logf("receiver bytes copy+focus transition=%d next=%d control=%d", len(held), len(next), len(control))
			if held != "" || next != control || control == "" {
				t.Fatal("focus transition leaked input or changed independent Enter")
			}
		})
	}
}

func TestTerminalEnterNativeEvidence(t *testing.T) {
	var cookie enterXCookie
	var event enterXIDeviceEvent
	if unsafe.Offsetof(cookie.data) != 48 || unsafe.Offsetof(event.detail) != 56 ||
		unsafe.Offsetof(event.window) != 72 || unsafe.Offsetof(event.flags) != 120 {
		t.Fatal("unexpected Xlib or XI2 amd64 layout")
	}
	k := enterKeys{held: mainEnter | keypadEnter}
	event = enterXIDeviceEvent{window: 17, detail: 104, flags: 1 << 16}
	cookie = enterXCookie{enterXHeader: enterXHeader{kind: 35, extension: 42, eventType: 2}, data: &event}
	k.x11Press(&cookie, 42, 18)
	k.x11Press(&cookie, 43, 17)
	if k.resumed != 0 {
		t.Fatal("accepted a different window or extension")
	}
	k.x11Press(&cookie, 42, 17)
	if k.resumed != keypadEnter || !k.takeKey(keypadEnter, true, false) {
		t.Fatal("missing XI2 keypad repeat")
	}
	event.flags = 0
	k.x11Press(&cookie, 42, 17)
	if k.takeKey(keypadEnter, true, false) {
		t.Fatal("fresh keypad press swallowed")
	}
	codes := [...]uint32{96, 28}
	keys := enterWLArray{size: unsafe.Sizeof(codes), data: &codes[0]}
	focus := enterWLFocus{window: 17, keys: &keys}
	k.waylandEnter(&focus, 18)
	if k.resumed != 0 {
		t.Fatal("accepted a different Wayland surface")
	}
	k.waylandEnter(&focus, 17)
	if k.resumed != mainEnter || !k.takeKey(mainEnter, true, false) {
		t.Fatal("Wayland entry must only resume a consumed press")
	}
	if k.resumed != 0 {
		t.Fatal("reused evidence after the first resumed press")
	}
	k.waylandEnter(&focus, 17)
	keys.size = 0
	k.waylandEnter(&focus, 17)
	if k.takeKey(mainEnter, true, false) {
		t.Fatal("fresh main press swallowed")
	}
}

func TestTerminalEnterWaylandDispatch(t *testing.T) {
	k := enterKeys{held: keypadEnter}
	// wl_argument is a union. A uint32 value leaves the other half
	// unspecified on amd64.
	args := [4]uintptr{0, 0, 1<<32 | 96, 1<<32 | 2}
	k.waylandKey(&args)
	if !k.takeKey(keypadEnter, true, false) {
		t.Fatal("compositor repeat leaked")
	}
	k.waylandKey(&args)
	args[3] = 1<<32 | 1
	k.waylandKey(&args)
	if k.takeKey(keypadEnter, true, false) {
		t.Fatal("independent compositor press swallowed")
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
	for _, mods := range []ui.Modifiers{ui.Ctrl, ui.Alt, ui.Ctrl | ui.Shift, ui.Alt | ui.Shift} {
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

func TestTerminalEnterSelectedSpaces(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	p.term.Feed([]byte("\x1b[H\x1b[2Ja      b"))
	w.Frame()
	w.Advance(time.Second)
	r := p.view.Bounds()
	cols, _ := p.term.Size()
	cell := float32(int((r.W - 12) / float32(cols)))
	h, top, _ := p.term.RowMetrics()
	start := ui.Point{X: r.X + 6 + 1.2*cell, Y: r.Y + top + h/2}
	end := ui.Point{X: r.X + 6 + 6.8*cell, Y: start.Y}
	w.Press(start, 0)
	w.MoveTo(end)
	w.Release(end)
	w.KeyPress(0, ui.KeyEnter)
	w.Type("\r")
	w.KeyRepeat(0, ui.KeyEnter)
	w.KeyRelease(0, ui.KeyEnter)
	if delta := p.delta(t); delta != "" {
		t.Fatalf("selected spaces leaked %d bytes", len(delta))
	}
	if got := w.Clipboard(); got != "      " {
		t.Fatalf("expected six selected spaces, got %d bytes", len(got))
	}
	w.Key(0, ui.KeyEnter)
	if p.delta(t) != "\r" {
		t.Fatal("next Enter blocked")
	}
}

func TestTerminalEnterExtractionFailure(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	p.term.Feed([]byte("\x1b[>11u"))
	p.drag(t, w, 0)
	original := selectionFunctions
	defer func() { selectionFunctions = original }()
	selectionFunctions = func() (formatSelection, freeSelection) {
		return func(uintptr, uintptr, selectionOptions, **byte, *uintptr) int32 {
			return -1 // GhosttyResult.OutOfMemory
		}, nil
	}
	w.KeyPress(0, ui.KeyEnter)
	w.Type("\r")
	w.KeyRepeat(0, ui.KeyEnter)
	w.KeyRelease(0, ui.KeyEnter)
	w.Frame()
	if p.delta(t) != "" || w.Clipboard() != "" || a.notice.Peek().kind != failed || a.notice.Peek().text != "Could not read selected text" {
		t.Fatal("extraction failure must be visible and consume Enter without copying")
	}
	selectionFunctions = original
	w.Key(0, ui.KeyEnter)
	if w.Clipboard() != selectionSample || p.delta(t) != "" {
		t.Fatal("selection not available for retry")
	}
	w.Key(0, ui.KeyEnter)
	if p.delta(t) == "" {
		t.Fatal("next Enter blocked")
	}
}
