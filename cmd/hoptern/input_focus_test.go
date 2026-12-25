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

func TestCtrlWGTKBindingPosition(t *testing.T) {
	for _, backend := range []string{"X11", "Wayland"} {
		for _, route := range []string{"custom", "remapped window", "remapped terminal"} {
			t.Run(backend+"/"+route, func(t *testing.T) {
				fixture := fixtureWindow
				if route == "remapped terminal" {
					fixture = terminalFixture
				}
				a, w := fixture(t)
				a.data.Settings.Keys = map[string]string{"close": "Ctrl+Shift+G"}
				a.data.Settings.CloseWithCtrlW = true
				a.save()
				first, _ := a.newTab(profile.Profile{ID: "first"}, nil)
				if route == "remapped terminal" {
					attachProbe(t, a, w, true, nil)
				} else {
					a.newTab(profile.Profile{ID: "second"}, nil)
				}
				w.Frame()
				k := &a.terminalEnter
				// Tester.KeyPress always uses the logical key as the physical
				// key. Replay both dispatch paths for W on the Z position.
				e := ui.KeyEvent{Mods: ui.Ctrl, Key: ui.KeyW, Code: ui.CodeKeyZ, Physical: ui.KeyZ}
				evdev := uint32(44)
				if route == "custom" {
					evdev = 34
				}
				press := func() {
					if route == "custom" {
						w.KeyPress(ui.Ctrl|ui.Shift, ui.KeyG)
					} else if !k.captureKey(a.c, e.Key, e.Code, true, false) {
						if route == "remapped window" {
							a.shortcut(e.Mods, e.Key)
						} else {
							a.dispatchShortcut(e, false)
						}
						w.Frame()
					}
				}
				press()
				if a.current.Peek() != first {
					t.Fatal("expected first close")
				}
				w.SetFocused(false)
				if backend == "Wayland" {
					keys := enterWLArray{size: 4, data: &evdev}
					k.waylandEnter(&enterWLFocus{window: 17, keys: &keys}, 17)
				}
				w.SetFocused(true)
				if backend == "X11" {
					event := enterXIDeviceEvent{window: 17, detail: evdev + 8, flags: 1 << 16}
					k.x11Press(&enterXCookie{enterXHeader: enterXHeader{kind: 35, extension: 42, eventType: 2}, data: &event}, 42, 17)
				}
				press()
				if a.current.Peek() != first {
					t.Fatal("resumed hold closed a second tab")
				}
				if route == "custom" {
					w.KeyRelease(0, ui.KeyG)
				} else if !k.captureKey(a.c, e.Key, e.Code, false, false) {
					t.Fatal("release reached the next tab")
				}
				press()
				if len(a.tabs) != 0 {
					t.Fatal("independent close swallowed")
				}
			})
		}
	}
}

func TestCtrlWGTKPhysicalIdentity(t *testing.T) {
	var k enterKeys
	press := k.own(ui.KeyW, ui.CodeKeyZ)
	k.nativePress(17, true) // W position belongs to a different key on this layout.
	if press.resumed {
		t.Fatal("logical W matched the wrong position")
	}
	k.nativePress(44, true)
	if !press.resumed || k.captureKey(nil, ui.KeyW, ui.CodeKeyW, false, false) {
		t.Fatal("unrelated release disturbed the held key")
	}
	if !k.captureKey(nil, ui.KeyZ, ui.CodeKeyZ, true, false) ||
		!k.captureKey(nil, ui.KeyUnknown, ui.CodeKeyZ, false, false) || k.trackingPress() {
		t.Fatal("changed logical key lost the physical hold or release")
	}
}

func TestDialogJumpNavigationHold(t *testing.T) {
	for name, key := range map[string]ui.Key{"Left": ui.KeyLeft, "Right": ui.KeyRight, "Tab": ui.KeyTab} {
		t.Run(name, func(t *testing.T) {
			a, w := fixtureWindow(t)
			pending := ui.NewSignal[*jumpChange](nil)
			a.show(&dialog{build: func() {
				a.jumpConfirmation(pending, func(*jumpChange) { t.Fatal("unexpected confirmation") })
				a.actions(func() { ui.PrimaryButton("Parent action").OnClick(func() {}) }).Focus()
			}})
			w.Frame()
			pending.Set(&jumpChange{})
			w.Frame()
			w.KeyPress(0, key)
			if !w.Focused("Clear credentials and save") {
				t.Fatal("navigation did not reach the child action")
			}
			w.Key(0, ui.KeyEscape)
			w.Frame()
			if pending.Peek() != nil || !a.modal.Peek() || !w.Focused("Cancel") {
				t.Fatal("Escape did not restore the parent")
			}
			w.KeyRepeat(0, key)
			w.KeyRelease(0, key)
			if !w.Focused("Cancel") {
				t.Fatal("child navigation escaped to the parent")
			}
			w.KeyPress(0, key)
			if !w.Focused("Parent action") {
				t.Fatal("fresh navigation in parent swallowed")
			}
			w.KeyRepeat(0, key)
			w.KeyRelease(0, key)
			if !w.Focused("Cancel") {
				t.Fatal("repeat within restored parent swallowed")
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
