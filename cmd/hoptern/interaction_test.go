package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func fixtureWindow(t *testing.T) (*app, *ui.Tester) {
	dir := t.TempDir()
	d, f, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Settings.Language = "en"
	a := newApp(dir, "", d)
	window := ui.NewTester(a.mount, 1100, 720)
	t.Cleanup(func() { a.shutdown(); a.jobs.Wait(); window.Close(); f.Close() })
	window.Frame()
	return a, window
}

func TestQuickDialogAndCancel(t *testing.T) {
	a, w := fixtureWindow(t)
	w.Key(ui.Ctrl|ui.Shift, ui.KeyQ)
	w.Frame()
	if !a.modal.Peek() {
		t.Fatal("quick command")
	}
	w.Type("ssh://tester@[::1]:2200")
	w.Key(0, ui.KeyEnter)
	w.Frame()
	w.Frame()
	if !w.HasText("Connect once") || !w.HasText("Save & connect") {
		t.Fatal("missing temporary connection actions")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if a.modal.Peek() || len(a.data.Profiles) != 0 || len(a.tabs) > 0 {
		t.Fatal("cancel changed workspace")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyN)
	w.Frame()
	if !w.HasText("Connect once") {
		t.Fatal("missing connect once in blank editor")
	}
}

func TestWorkspaceLocal(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	a, w := fixtureWindow(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ENV", "")
	t.Setenv("HISTFILE", os.DevNull)
	a.data.Settings.LocalShell = testShell()
	wait := func(ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			w.Frame()
			if ok() {
				return
			}
			time.Sleep(time.Millisecond * 5)
		}
		t.Fatal("workspace transition timed out")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyL)
	wait(func() bool { return len(a.tabs) == 1 && a.tabs[0].term != nil })
	first := a.current.Peek()
	w.Key(ui.Ctrl|ui.Shift, ui.KeyQ)
	w.Frame()
	w.Key(0, ui.KeyEscape)
	w.Frame()
	w.Frame()
	if !w.Focused("Terminal") {
		t.Fatal("quick cancel lost focus")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyT)
	wait(func() bool { return len(a.tabs) == 2 && a.tabs[1].term != nil })
	if first.term == a.tabs[1].term {
		t.Fatal("shared local terminal")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyW)
	w.Frame()
	if len(a.tabs) != 1 || a.current.Peek() != first {
		t.Fatal("wrong close target")
	}
	if err := w.Click("New"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.Click("Quick connect    Ctrl+Shift+Q"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !a.modal.Peek() {
		t.Fatal("menu failed")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	w.Frame()
	if !w.Focused("Terminal") {
		t.Fatal("menu cancel lost focus")
	}
	a.find()
	w.Frame()
	w.Frame()
	if !a.search.FocusWithin() {
		t.Fatal("sidebar focus")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan bool, 1)
	go func() { result <- a.trust(ctx, "fixture.invalid:22", "SHA256:fixture") }()
	wait(func() bool { return a.modal.Peek() })
	w.Key(0, ui.KeyEscape)
	w.Frame()
	w.Frame()
	if <-result || !a.search.FocusWithin() {
		t.Fatal("background confirmation stole focus")
	}
	first.view.Focus()
	w.Frame()
	w.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	wait(func() bool { return w.Focused("Find in terminal") })
	w.Type("needle")
	w.Key(0, ui.KeyEscape)
	wait(func() bool { return !first.find.Peek() && w.Focused("Terminal") })
	w.Type("exit 6")
	w.Key(0, ui.KeyEnter)
	wait(func() bool { return first.failed.Peek() })
	if !strings.HasSuffix(first.state.Peek(), "exit 6") {
		t.Fatal("lost exit status")
	}
}

func TestConfirmChangedMembers(t *testing.T) {
	a, w := fixtureWindow(t)
	p := profile.Profile{ID: "stable", Host: "fixture.invalid", User: "tester", Port: 22, Name: "fixture"}
	add := func() *tab {
		tab, ctx := a.newTab(p, nil)
		tab.actual = destination(a.data, p)
		r, err := a.ssh.Reserve(ctx, tab.actual, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		tab.generation = r.Generation
		return tab
	}
	first, second := add(), add()
	a.confirmDisconnect(p.ID, first)
	w.Frame()
	a.closeTab(second)
	third := add()
	if err := w.Click("Disconnect"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	w.Frame()
	if !a.modal.Peek() || third.failed.Peek() || first.failed.Peek() {
		t.Fatal("stale confirmation")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if third.failed.Peek() || first.failed.Peek() {
		t.Fatal("cancel disconnected")
	}
	a.confirmDisconnect(p.ID, first)
	w.Frame()
	if err := w.Click("Disconnect"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !third.failed.Peek() || !first.failed.Peek() {
		t.Fatal("did not disconnect confirmed members")
	}
}

func TestHiddenCloseIsSwitch(t *testing.T) {
	a := &app{language: ui.NewSignal("en"), current: ui.NewSignal[*tab](nil), revision: ui.NewSignal(0)}
	target := &tab{ordinal: 1, cancel: func() {}}
	a.tabs = []*tab{target}
	w := ui.NewTester(func() { a.tabButton(target, 1, func() float32 { return 65 }, false, ui.NewSignal(stripClick{})) }, 100, 48)
	defer w.Close()
	w.Frame()
	at := ui.Point{X: 53, Y: 16}
	w.PressButton(at, 0, 1)
	w.ReleaseButton(at, 0)
	w.Frame()
	if len(a.tabs) != 1 || a.current.Peek() != target {
		t.Fatalf("hidden control intercepted switch: %d, %v", len(a.tabs), a.current.Peek() == target)
	}
}

func TestSidebarSearchScope(t *testing.T) {
	a, w := fixtureWindow(t)
	a.find()
	w.Frame()
	w.Frame()
	w.Key(ui.Ctrl|ui.Shift, ui.KeyL)
	w.Frame()
	if len(a.tabs) > 0 {
		t.Fatal("search opened local shell")
	}
}

func TestReopenChangedKey(t *testing.T) {
	a, w := fixtureWindow(t)
	p := profile.Profile{ID: "stable", User: "tester", Host: "fixture.invalid", Port: 22}
	old, _ := a.newTab(p, nil)
	old.actual = destination(a.data, p)
	old.failed.Set(true)
	p.KeyPath = "/fixture/key"
	a.data = a.data.With(p, false)
	a.reopen(old, true)
	w.Frame()
	if !w.HasText("/fixture/key") {
		t.Fatal("missing new identity")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if a.current.Peek() != old || len(a.tabs) != 1 {
		t.Fatal("cancel replaced tab")
	}
}

func TestDragTitles(t *testing.T) {
	for _, width := range []float32{160, 64, 36} {
		left, right := &tab{label: "left", ordinal: 1}, &tab{label: "right", ordinal: 1}
		a := &app{tabs: []*tab{left, right}, language: ui.NewSignal("en"), current: ui.NewSignal[*tab](nil), revision: ui.NewSignal(0)}
		w := ui.NewTester(func() {
			ui.Row().Children(func() {
				click := ui.NewSignal(stripClick{})
				a.tabButton(left, 1, func() float32 { return width }, true, click)
				a.tabButton(right, 2, func() float32 { return width }, false, click)
			})
		}, 400, 60)
		w.Frame()
		w.Drag(ui.Point{X: 10, Y: 16}, ui.Point{X: width + 10, Y: 16})
		w.Close()
		if a.tabs[0] != right {
			t.Errorf("title drag at %g", width)
		}
	}
}

func TestStripCenterDrag(t *testing.T) {
	for _, n := range []int{10, 20} {
		a := &app{language: ui.NewSignal("en"), revision: ui.NewSignal(0), theme: ui.NewSignal(ui.LightTheme())}
		for range n {
			a.tabs = append(a.tabs, &tab{label: "fixture", ordinal: 1})
		}
		first, active := a.tabs[0], a.tabs[n-1]
		a.current = ui.NewSignal(active)
		w := ui.NewTester(func() {
			a.c = ui.Current()
			ui.Row().Style(s.Width(428), s.Height(34)).Children(a.tabStrip)
		}, 440, 60)
		w.Frame()
		w.Frame()
		w.Frame()
		_, width := tabWidths(400, n)
		from := ui.Point{X: width / 2, Y: 16}
		to := ui.Point{X: width * 2.5, Y: 16}
		w.PressButton(from, 0, 1)
		if a.current.Peek() != active {
			t.Fatal("drag press changed selection")
		}
		w.Frame()
		w.MoveTo(to)
		w.Frame()
		w.ReleaseButton(to, 0)
		w.Frame()
		if a.current.Peek() != active || a.tabs[2] != first {
			t.Errorf("center drag, width %g, selected %t, destination %d", width, a.current.Peek() == active, slices.Index(a.tabs, first))
		}
		w.Close()
	}
}

func testShell() string {
	if filepath.Separator == '\\' {
		return filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	return "/bin/sh"
}
