package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestCtrlWPreferenceAndScope(t *testing.T) {
	a, w := fixtureWindow(t)
	first, _ := a.newTab(profile.Profile{ID: "one", Name: "One"}, nil)
	second, _ := a.newTab(profile.Profile{ID: "two", Name: "Two"}, nil)
	w.Frame()
	w.Key(ui.Ctrl, ui.KeyW)
	if a.current.Peek() != second || a.data.Settings.CloseWithCtrlW {
		t.Fatal("Ctrl+W enabled by default")
	}
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	a.settings()
	w.Frame()
	click("Shortcuts")
	if !w.HasText("Bash") {
		t.Fatal("missing terminal conflict warning")
	}
	click("Also use Ctrl+W to close the current tab")
	click("Apply")
	if !a.data.Settings.CloseWithCtrlW || a.keyText("close") == "" || a.modal.Peek() {
		t.Fatal("preference not applied")
	}
	a.search.Focus()
	w.Key(ui.Ctrl, ui.KeyW)
	a.ask("Confirm", "Proceed", func() {}, nil)
	w.Frame()
	w.Key(ui.Ctrl, ui.KeyW)
	w.Key(0, ui.KeyEscape)
	click("New")
	w.Key(ui.Ctrl, ui.KeyW)
	w.Key(0, ui.KeyEscape)
	if a.current.Peek() != second {
		t.Fatal("closed behind a field, modal or menu")
	}
	w.ClickAt(ui.Point{X: 720, Y: 190})
	w.KeyPress(ui.Ctrl, ui.KeyW)
	w.KeyRepeat(ui.Ctrl, ui.KeyW)
	w.KeyRepeat(0, ui.KeyW)
	w.KeyRelease(0, ui.KeyW)
	if len(a.tabs) != 1 || a.current.Peek() != first {
		t.Fatal("held shortcut did not close exactly the current tab")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyW)
	if len(a.tabs) != 0 || a.current.Peek() != nil {
		t.Fatal("standard close shortcut did not return to welcome")
	}
}

func TestCtrlWBindings(t *testing.T) {
	for _, id := range []string{"tree", "refresh"} {
		d := importFixture()
		d.Settings.Keys = map[string]string{id: "Ctrl+W"}
		if err := validateImport(d); err != nil {
			t.Fatal("legacy binding rejected", err)
		}
		d.Settings.CloseWithCtrlW = true
		if validateImport(d) == nil {
			t.Fatal("accepted conflict", id)
		}
	}
	a, w := fixtureWindow(t)
	a.data.Settings.Keys = map[string]string{"close": "Ctrl+Shift+G"}
	a.data.Settings.CloseWithCtrlW = true
	a.save()
	a.newTab(profile.Profile{ID: "one"}, nil)
	a.newTab(profile.Profile{ID: "two"}, nil)
	w.Frame()
	w.Key(ui.Ctrl|ui.Shift, ui.KeyG)
	if len(a.tabs) != 1 {
		t.Fatal("custom close was lost")
	}
	a.data.Settings.Keys = map[string]string{"close": "Ctrl+W"}
	a.data.Settings.CloseWithCtrlW = false
	a.save()
	w.Frame()
	w.Key(ui.Ctrl, ui.KeyW)
	if len(a.tabs) != 0 {
		t.Fatal("disabled extra binding masked custom Ctrl+W")
	}
}
