package main

import (
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestWelcomeShortcutsWithoutFocus(t *testing.T) {
	a, w := fixtureWindow(t)
	a.data.Settings.LocalShell = testShell()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("HISTFILE", os.DevNull)
	t.Setenv("ENV", "")
	clearFocus := func() { w.ClickAt(ui.Point{X: 720, Y: 190}); w.Frame() }
	for _, key := range []ui.Key{ui.KeyN, ui.KeyQ} {
		clearFocus()
		w.Key(ui.Ctrl|ui.Shift, key)
		w.Frame()
		if !a.modal.Peek() {
			t.Errorf("missing command %v", key)
		}
		w.Key(0, ui.KeyEscape)
		w.Frame()
	}
	for _, step := range []struct {
		k    ui.Key
		zoom int
	}{{ui.KeyEqual, 110}, {ui.KeyMinus, 100}, {ui.Key0, 100}} {
		clearFocus()
		w.Key(ui.Ctrl, step.k)
		w.Frame()
		if a.data.Settings.Zoom != step.zoom {
			t.Errorf("zoom %d", step.zoom)
		}
	}
	clearFocus()
	w.Key(ui.Ctrl, ui.KeyK)
	w.Frame()
	w.Frame()
	if !a.search.FocusWithin() {
		t.Error("find connections")
	}
	clearFocus()
	w.Key(ui.Ctrl|ui.Shift, ui.KeyL)
	w.Frame()
	if len(a.tabs) != 1 || a.tabs[0].local == nil {
		t.Fatal("missing local terminal")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyT)
	w.Frame()
	if len(a.tabs) != 2 {
		t.Fatal("duplicate")
	}
	w.Key(ui.Ctrl, ui.KeyTab)
	w.Frame()
	if a.current.Peek() != a.tabs[0] {
		t.Fatal("switch")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyW)
	w.Frame()
	if len(a.tabs) != 1 {
		t.Fatal("close")
	}
	a.closeTab(a.tabs[0])
	a.data.Settings.Keys = map[string]string{"local": "Ctrl+Shift+G"}
	a.save()
	w.Frame()
	clearFocus()
	w.Key(ui.Ctrl|ui.Shift, ui.KeyL)
	w.Frame()
	if len(a.tabs) != 0 {
		t.Fatal("old shortcut still enabled")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyG)
	w.Frame()
	if len(a.tabs) != 1 || a.tabs[0].local == nil {
		t.Fatal("custom shortcut inactive")
	}
}

func TestMiddleClickTab(t *testing.T) {
	a, w := fixtureWindow(t)
	first, _ := a.newTab(profile.Profile{ID: "first", Name: "First"}, nil)
	second, _ := a.newTab(profile.Profile{ID: "second", Name: "Second"}, nil)
	w.Frame()
	w.Frame()
	click := func(name string) {
		r, ok := w.Find(name)
		if !ok {
			t.Fatal("missing tab", name)
		}
		w.PressButton(r.Center(), 2, 1)
		w.ReleaseButton(r.Center(), 2)
		w.Frame()
	}
	r, ok := w.Find(first.name())
	if !ok {
		t.Fatal("missing first tab")
	}
	w.PressButton(r.Center(), 2, 1)
	w.ReleaseButton(ui.Point{X: 720, Y: 190}, 2)
	w.Frame()
	if len(a.tabs) != 2 || a.current.Peek() != second {
		t.Fatal("middle release outside tab changed the session")
	}
	click(first.name())
	if len(a.tabs) != 1 || a.current.Peek() != second {
		t.Fatal("inactive tab not closed independently")
	}
	click(second.name())
	if len(a.tabs) != 0 || a.current.Peek() != nil {
		t.Fatal("active tab not closed")
	}
}

func TestBasicRoute(t *testing.T) {
	a, w := fixtureWindow(t)
	j := profile.Profile{ID: "gateway", Name: "Gateway", Host: "gateway.invalid", User: "tester", Port: 22}
	p := profile.Profile{ID: "dest", Name: "Destination", Host: "dest.invalid", User: "tester", Port: 22}
	a.data = a.data.With(j, false).With(p, false)
	click := func(text string) {
		t.Helper()
		if err := w.Click(text); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	a.editor(p)
	w.Frame()
	click("Jump host")
	click("Save")
	if !a.modal.Peek() {
		t.Fatal("missing jump silently saved direct")
	}
	click("Select jump host")
	click(j.Name + " · " + endpoint(j))
	click("Save")
	p, _ = a.saved(p.ID)
	if p.JumpID != j.ID {
		t.Fatal("jump not saved")
	}
	a.editor(p)
	w.Frame()
	if !w.HasText("Gateway") {
		t.Fatal("missing selected jump")
	}
	click("Direct")
	click("Save")
	p, _ = a.saved(p.ID)
	if p.JumpID != "" {
		t.Fatal("direct retained jump")
	}
}

func TestMenuShortcutScope(t *testing.T) {
	a, w := fixtureWindow(t)
	tab, _ := a.newTab(profile.Profile{ID: "one", Name: "One"}, nil)
	w.Frame()
	w.Frame()
	if err := w.Click("New"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !w.HasText("Local terminal") {
		t.Fatal("menu not open")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyW)
	w.Frame()
	if a.current.Peek() != tab {
		t.Fatal("closed behind menu")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	w.Key(ui.Ctrl|ui.Shift, ui.KeyW)
	w.Frame()
	if len(a.tabs) != 0 {
		t.Fatal("shortcut not restored")
	}
}

func TestMixedButtonsDoNotCloseTab(t *testing.T) {
	a, w := fixtureWindow(t)
	tab, _ := a.newTab(profile.Profile{ID: "one", Name: "One"}, nil)
	w.Frame()
	w.Frame()
	r, ok := w.Find(tab.name())
	if !ok {
		t.Fatal("no tab")
	}
	w.PressButton(ui.Point{X: 720, Y: 190}, 2, 1)
	w.PressButton(r.Center(), 0, 1)
	w.ReleaseButton(r.Center(), 2)
	w.ReleaseButton(r.Center(), 0)
	w.Frame()
	if a.current.Peek() != tab {
		t.Fatal("unmatched middle release closed tab")
	}
}

func TestCloseButtonMatchesPress(t *testing.T) {
	a, w := fixtureWindow(t)
	tab, _ := a.newTab(profile.Profile{ID: "one", Name: "One"}, nil)
	w.Frame()
	w.Frame()
	r, ok := w.Find("Close tab")
	if !ok {
		t.Fatal("no close button")
	}
	w.PressButton(ui.Point{X: 720, Y: 190}, 0, 1)
	w.PressButton(r.Center(), 2, 1)
	w.ReleaseButton(r.Center(), 0)
	w.ReleaseButton(r.Center(), 2)
	w.Frame()
	if a.current.Peek() != tab {
		t.Fatal("unmatched primary release closed tab")
	}
	w.ClickAt(r.Center())
	w.Frame()
	if len(a.tabs) != 0 {
		t.Fatal("ordinary close button click ignored")
	}
}
