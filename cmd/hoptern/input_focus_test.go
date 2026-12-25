package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestCtrlWGTKFocus(t *testing.T) {
	for _, tc := range []struct {
		name          string
		wayland, held bool
	}{
		{"X11 held", false, true}, {"X11 released outside", false, false},
		{"Wayland held", true, true}, {"Wayland released outside", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, w := fixtureWindow(t)
			a.data.Settings.CloseWithCtrlW = true
			a.save()
			first, _ := a.newTab(profile.Profile{ID: "first"}, nil)
			a.newTab(profile.Profile{ID: "second"}, nil)
			w.Frame()
			w.KeyPress(ui.Ctrl, ui.KeyW)
			if a.current.Peek() != first {
				t.Fatal("expected first close")
			}
			w.SetFocused(false)
			if tc.wayland {
				keys := []uint32{29}
				if tc.held {
					keys = append(keys, 17) // KEY_W
				}
				array := enterWLArray{size: uintptr(4 * len(keys)), data: &keys[0]}
				a.terminalEnter.waylandEnter(&enterWLFocus{window: 17, keys: &array}, 17)
			}
			w.SetFocused(true)
			if !tc.wayland {
				event := enterXIDeviceEvent{window: 17, detail: 17 + 8}
				if tc.held {
					event.flags = 1 << 16
				}
				cookie := enterXCookie{enterXHeader: enterXHeader{kind: 35, extension: 42, eventType: 2}, data: &event}
				a.terminalEnter.x11Press(&cookie, 42, 17)
			}
			if tc.held {
				// MyGo clears Repeat on GTK blur, even for a resumed hold.
				w.KeyPress(ui.Ctrl, ui.KeyW)
				w.KeyRepeat(ui.Ctrl, ui.KeyW)
				w.KeyRelease(ui.Ctrl, ui.KeyW)
				if a.current.Peek() != first {
					t.Fatal("resumed Ctrl+W closed the next tab")
				}
			}
			w.Key(ui.Ctrl, ui.KeyW)
			if len(a.tabs) != 0 {
				t.Fatal("independent Ctrl+W swallowed")
			}
		})
	}
}

func TestTerminalDialogNavigationHold(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  ui.Key
	}{
		{"Left", ui.KeyLeft}, {"Right", ui.KeyRight}, {"Tab", ui.KeyTab},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, w := terminalFixture(t)
			p := attachProbe(t, a, w, true, nil)
			p.term.Feed([]byte("\x1b[>11u")) // Kitty keyboard with event types
			const text = "sample\n"
			p.term.Paste(text)
			want := p.delta(t)
			w.SetClipboard(text)
			if !w.Command("paste") {
				t.Fatal("no paste handler")
			}
			w.Frame()
			w.KeyPress(0, tc.key)
			if !w.Focused("Paste") {
				t.Fatal("navigation missed Paste")
			}
			w.Key(0, ui.KeyEnter)
			w.Frame()
			if !w.Focused("Terminal") || want == "" || p.delta(t) != want {
				t.Fatal("paste activation failed")
			}
			w.KeyRepeat(0, tc.key)
			w.KeyRelease(0, tc.key)
			if p.delta(t) != "" {
				t.Fatal("navigation repeat or release reached terminal")
			}
			w.Key(0, tc.key)
			if p.delta(t) == "" {
				t.Fatal("independent navigation key swallowed")
			}
		})
	}
}

func TestTerminalCtrlWWithFindOpen(t *testing.T) {
	a, w := terminalFixture(t)
	a.data.Settings.CloseWithCtrlW = true
	a.save()
	p := attachProbe(t, a, w, true, nil)
	p.find.Set(true)
	w.Frame()
	w.Frame()
	w.Key(ui.Ctrl, ui.KeyW)
	if a.current.Peek() != p.tab || !w.Focused("Find in terminal") {
		t.Fatal("Ctrl+W closed while editing find text")
	}
	w.ClickAt(p.view.Bounds().Center())
	w.Frame()
	if !p.find.Peek() || !w.Focused("Terminal") {
		t.Fatal("expected terminal focus and open find bar")
	}
	w.Key(ui.Ctrl, ui.KeyW)
	if a.current.Peek() != nil {
		t.Fatal("open find bar blocked terminal Ctrl+W")
	}
}

func TestTerminalRestoreButtonOnCancel(t *testing.T) {
	a, w := terminalFixture(t)
	attachProbe(t, a, w, true, nil)
	if err := w.Focus("Close tab"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []ui.Key{ui.KeyQ, ui.KeyN} {
		w.Key(ui.Ctrl|ui.Shift, key)
		w.Frame()
		if !a.modal.Peek() {
			t.Fatal("dialog did not open")
		}
		w.Key(0, ui.KeyEscape)
		w.Frame()
		w.Frame()
		if !w.Focused("Close tab") {
			t.Errorf("dialog shortcut %v lost original button focus", key)
		}
	}
}
