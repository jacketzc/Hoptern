package main

import (
	"net"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestEditorDraftAndInheritance(t *testing.T) {
	a, w := fixtureWindow(t)
	a.data.Settings.Timeout = 41
	p := profile.Profile{ID: "draft", Host: "host.invalid", Port: 22, Name: "Draft", User: "tester", Terminal: profile.Terminal{Palette: "auto", LineHeight: 120}}
	a.data = a.data.With(p, false)
	a.editor(p)
	w.Frame()
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	label, ok := w.Find("Name")
	if !ok {
		t.Fatal("missing name")
	}
	w.ClickAt(ui.Point{X: label.X + label.W + 40, Y: label.Center().Y})
	w.Key(ui.Ctrl, ui.KeyA)
	w.Type("Updated")
	click("Advanced")
	if !w.HasText("Effective 41 s") || !w.HasText("Keepalive disabled") {
		t.Fatal("missing effective settings")
	}
	w.Key(0, ui.KeyRight)
	w.Frame()
	if !w.HasText("KEX") {
		t.Fatal("tab arrow did not select algorithms")
	}
	click("Terminal")
	click("Basic")
	click("Save")
	saved, _ := a.saved(p.ID)
	if saved.Name != "Updated" || saved.Timeout != 0 || saved.Keepalive != 0 || saved.Terminal != p.Terminal {
		t.Fatal("draft or inherited values changed")
	}
}

func TestEditorProbeFailureScope(t *testing.T) {
	a, w := fixtureWindow(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		if conn, err := listener.Accept(); err == nil {
			conn.Close()
		}
	}()
	p := profile.Profile{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Name: "Probe", User: "tester"}
	a.editor(p)
	w.Frame()
	if err := w.Click("Advanced"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.Click("Test"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		w.Frame()
		if !w.HasText("Test failed") {
			continue
		}
		if !w.HasText("Effective 15 s") || a.notice.Peek().text != "" || a.testing != nil {
			t.Fatal("probe returned to wrong page or repeated its result")
		}
		w.Key(0, ui.KeyEnter)
		w.Frame()
		if !a.modal.Peek() || !w.HasText("Effective 15 s") {
			t.Fatal("Enter after probe dismissed the editor or changed pages")
		}
		if err := w.Click("Basic"); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		if !w.HasText("Test failed") {
			t.Fatal("changing pages cleared result")
		}
		if err := w.Click("Jump host"); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		if w.HasText("Test failed") {
			t.Fatal("stale result after route change")
		}
		return
	}
	t.Fatal("probe did not return")
}

func TestEditorNarrowAndCancel(t *testing.T) {
	a, w := fixtureWindow(t)
	a.data.Settings.Zoom = 200
	a.preferences()
	w.Resize(800, 520)
	w.Frame()
	a.editor(profile.Profile{})
	w.Frame()
	a.writing = true
	if err := w.Click("Close"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !a.modal.Peek() {
		t.Fatal("close bypassed pending write")
	}
	a.writing = false
	if err := w.Click("Save & connect"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.Click("Advanced"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	w.Key(0, ui.KeyLeft)
	w.Frame()
	if !w.HasText("Host") {
		t.Fatal("left arrow did not select Basic")
	}
	w.Key(0, ui.KeyRight)
	w.Frame()
	if !w.HasText("Effective 15 s") {
		t.Fatal("switching to Basic moved focus out of tabs")
	}
	if err := w.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if a.modal.Peek() || len(a.data.Profiles) > 0 {
		t.Fatal("cancel changed data")
	}
}

func TestOptionalEditorValues(t *testing.T) {
	for _, n := range []int{0, 1, 86400} {
		if optionalValue(optionalNumber(n), 86400) != n {
			t.Fatal(n)
		}
	}
	if optionalValue(ui.NewSignal("oops"), 86400) != -1 || parseNumber(ui.NewSignal(""), 65535) != -1 {
		t.Fatal("invalid number accepted")
	}
	for _, v := range []profile.Terminal{{}, {Points: 8, LineHeight: 80}, {Points: 32, LineHeight: 200}} {
		if got, ok := terminalForm(v).read(); !ok || got != v {
			t.Fatal("terminal round trip")
		}
	}
	for _, v := range []profile.Terminal{{Points: 7}, {Points: 33}, {LineHeight: 79}, {LineHeight: 201}} {
		if _, ok := terminalForm(v).read(); ok {
			t.Fatal("invalid terminal setting accepted")
		}
	}
}

func TestFormInitialFocus(t *testing.T) {
	a, w := fixtureWindow(t)
	a.settings()
	w.Frame()
	w.Key(0, ui.KeyEnter)
	w.Frame()
	if !a.modal.Peek() {
		t.Fatal("Enter closed preferences")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	a.editor(profile.Profile{})
	w.Frame()
	if !w.Focused("Host") {
		t.Fatal("new connection lost initial host focus")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	a.editor(profile.Profile{User: "tester", Host: "host.invalid", Port: 22})
	w.Frame()
	if !w.Focused("Password") {
		t.Fatal("prefilled connection lost password focus")
	}
}
