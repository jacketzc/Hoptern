package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"os"
	"strings"
	"testing"
	"time"
)

func fixtureWindow(t *testing.T) (*app, *ui.Tester) {
	dir := t.TempDir()
	d, f, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Settings.Language = "en"
	a := &app{dir: dir, data: d, ssh: remote.New(dir), saves: make(chan profile.Data, 1), folds: map[string]bool{}}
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
	t.Setenv("ENV", "")
	t.Setenv("HISTFILE", "/dev/null")
	a.data.Settings.LocalShell = "/bin/sh"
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
		tab.actual = target(p)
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
