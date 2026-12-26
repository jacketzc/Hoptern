package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func TestDialogSafeDefaults(t *testing.T) {
	a, w := fixtureWindow(t)
	a.showQueueDetails(transfer.Task{State: transfer.Conflict, Request: transfer.Request{Upload: true}, UploadUnavailable: true})
	w.Frame()
	if !w.Focused("Close") {
		t.Fatal("conflict should default to Close")
	}
	w.Key(0, ui.KeyLeft)
	if !w.Focused("Rename") {
		t.Fatal("arrow did not skip unavailable overwrite or wrapped into the input")
	}
	w.Key(0, ui.KeyEscape)
	a.updateDetails()
	w.Frame()
	if !w.Focused("Close") {
		t.Fatal("update should default to Close")
	}
	w.Key(0, ui.KeyEnter)
	tab, _ := a.newTab(profile.Profile{ID: "fixture"}, nil)
	w.Frame()
	a.requestQuit()
	w.Frame()
	if !w.Focused("Cancel") {
		t.Fatal("quit should default to Cancel")
	}
	w.Key(0, ui.KeyEnter)
	if a.closing || a.modal.Peek() || a.current.Peek() != tab {
		t.Fatal("default quit action affected the workspace")
	}
}

func TestDialogKeysAndFocus(t *testing.T) {
	a, w := fixtureWindow(t)
	a.search.Focus()
	w.Frame()
	calls := 0
	a.show(&dialog{build: func() {
		a.actions(func() {
			ui.Button("Disabled").Disabled(true)
			ui.PrimaryButton("Proceed").OnClick(func() { calls++; a.finish() })
		})
	}})
	w.Frame()
	check := func(name string) {
		t.Helper()
		if !w.Focused(name) {
			t.Fatal("expected focus on", name)
		}
	}
	check("Cancel")
	w.Key(0, ui.KeyLeft)
	check("Proceed")
	w.Key(0, ui.KeyRight)
	check("Cancel")
	w.Key(0, ui.KeyTab)
	check("Proceed")
	w.Key(ui.Shift, ui.KeyTab)
	check("Cancel")
	w.Key(0, ui.KeyRight)
	if !w.CodeDown(0, ui.CodeNumpadEnter) {
		t.Fatal("keypad Enter not handled")
	}
	w.Type("\r")
	w.CodeUp(0, ui.CodeNumpadEnter)
	w.Frame()
	if calls != 1 || a.modal.Peek() || !a.search.FocusWithin() || a.query.Peek() != "" {
		t.Fatal("keypad activation leaked or lost original focus")
	}
	a.show(&dialog{build: func() {
		ui.Button("Done").OnClick(func() { calls++; a.finish() })
	}})
	w.Frame()
	check("Done")
	w.KeyPress(0, ui.KeySpace)
	w.KeyRepeat(0, ui.KeySpace)
	w.KeyRelease(0, ui.KeySpace)
	if calls != 2 || a.modal.Peek() {
		t.Fatal("Space did not activate exactly once")
	}
}

func TestDialogHeldKeysAndText(t *testing.T) {
	a, w := fixtureWindow(t)
	yes, no := 0, 0
	ask := func() {
		a.ask("Confirm", "Proceed", func() { yes++ }, func() { no++ })
	}
	ask()
	ask()
	ask()
	w.Frame()
	w.KeyPress(0, ui.KeyEnter)
	w.Frame()
	w.Frame()
	w.KeyRepeat(0, ui.KeyEnter)
	w.KeyRelease(0, ui.KeyEnter)
	if yes != 0 || no != 1 || !w.Focused("Cancel") {
		t.Fatal("held Enter advanced through confirmations")
	}
	w.KeyPress(0, ui.KeyEscape)
	w.Frame()
	w.Frame()
	w.KeyRepeat(0, ui.KeyEscape)
	w.KeyRelease(0, ui.KeyEscape)
	if no != 2 || !w.Focused("Cancel") {
		t.Fatal("held Escape dismissed another dialog")
	}
	w.Key(0, ui.KeyRight)
	w.Key(0, ui.KeyEnter)
	if yes != 1 || no != 2 || a.modal.Peek() {
		t.Fatal("independent Enter failed")
	}

	value := ui.NewSignal("")
	a.show(&dialog{build: func() {
		ui.TextInput(value).OnSubmit(a.finish).Focus()
		a.actions(func() { ui.PrimaryButton("Proceed").OnClick(a.finish) })
	}})
	w.Frame()
	w.Type("ab")
	w.Key(0, ui.KeyLeft)
	w.Type(" ")
	if value.Peek() != "a b" {
		t.Fatal("arrow escaped the text field")
	}
	w.Compose("zhong", 5)
	w.Key(0, ui.KeyEnter)
	if !a.modal.Peek() {
		t.Fatal("composition submitted the form")
	}
	w.Compose("", 0)
	w.Key(0, ui.KeyEnter)
	if a.modal.Peek() {
		t.Fatal("text submit was blocked")
	}
}

func TestPasteDialogSnapshot(t *testing.T) {
	a, w := fixtureWindow(t)
	original := strings.Repeat("a\t b\r\n", 500) + "\x1b  \t\r\n\n"
	var received []string
	show := func() {
		a.show(&dialog{build: func() {
			a.pasteDialog("Fixture", original, func(v string) { received = append(received, v) })
		}})
		w.Frame()
		if !w.Focused("Cancel") || !w.HasText("Preview truncated") || !w.HasText("502 lines") ||
			!w.HasText("Fixture") || w.Checked("Remove trailing newlines") {
			t.Fatal("missing metadata or unsafe defaults")
		}
	}
	show()
	w.Key(0, ui.KeyEnter)
	show()
	w.SetClipboard("changed")
	w.Key(0, ui.KeyRight)
	w.Key(0, ui.KeySpace)
	show()
	w.Key(ui.Shift, ui.KeyTab)
	w.Key(0, ui.KeySpace)
	w.Key(0, ui.KeyTab)
	w.Key(0, ui.KeyRight)
	w.Key(0, ui.KeyEnter)
	if len(received) != 2 || received[0] != original || received[1] != strings.TrimRight(original, "\r\n") {
		t.Fatal("confirmation did not use the original snapshot and selected trim policy")
	}
}
