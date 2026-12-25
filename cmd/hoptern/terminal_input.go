package main

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// A copy starts only in a focused terminal. The window owns the rest of
// the press, even when its tab is closed or another control takes focus.
type enterKey uint8

const (
	mainEnter enterKey = 1 << iota
	keypadEnter
)

func enterFor(key ui.Key, code ui.KeyCode) enterKey {
	if code == ui.CodeNumpadEnter {
		return keypadEnter
	}
	if key == ui.KeyEnter || code == ui.CodeEnter {
		return mainEnter
	}
	return 0
}

type enterKeys struct {
	held enterKey
	text enterKey
	// A native menu can release the UI key while the user still holds
	// it. Remember only enough to recognize a confirmed repeat. A menu
	// can also take the physical up, so a fresh down always ends a lift.
	lifted enterKey
	inMenu func() bool
	// GTK clears MyGo's repeat tracking on blur. Only backend evidence
	// can distinguish a resumed hold from a fresh press after a lost up.
	resumed enterKey
}

func (k *enterKeys) takeKey(key enterKey, down, repeat bool) bool {
	if key == 0 {
		return false
	}
	held, lifted := k.held&key != 0, k.lifted&key != 0
	resumed := k.resumed&key != 0
	k.held &^= key
	k.lifted &^= key
	k.resumed &^= key
	if !down {
		k.text &^= key
		// HeldKeys.Track normally drops the real up after LiftAll, but
		// SurfaceBlur clears that filter. Consume a second up only once.
		if held && (k.inMenu == nil || k.inMenu()) {
			k.lifted |= key
		}
		return held || lifted
	}
	k.text = 0
	if held && (repeat || resumed) || lifted && repeat {
		k.held |= key
		k.text = key
		return true
	}
	return false
}

func (a *app) terminalView(t *tab) ui.Element {
	view := terminal.View(t.term)
	composing := false
	// Shift can force a local selection when a remote program owns the
	// mouse. Only the same continuous hold may carry through to Enter.
	var start ui.Point
	var shiftPress, shiftDrag bool
	resetDrag := func() { shiftPress, shiftDrag = false, false }
	ui.Effect(func() {
		if a.c.Modifiers()&ui.Shift == 0 {
			resetDrag()
		}
	})
	view.OnPointer(func(e ui.PointerEvent) {
		switch e.Kind {
		case ui.PointerPress:
			resetDrag()
			shiftPress = e.Button == 0 && e.Mods == ui.Shift
			start = e.Window
		case ui.PointerMove:
			if shiftPress && e.Button == 0 && e.Window != start {
				shiftPress = false
				shiftDrag = terminalSelecting(t.term)
			}
		case ui.PointerRelease:
			shiftPress = false
			if e.Mods&ui.Shift == 0 {
				shiftDrag = false
			}
		case ui.PointerCancel:
			resetDrag()
		}
	})
	view.ObserveInput(func(e ui.InputEvent) {
		switch e.Kind {
		case ui.InputKeyDown:
			if enterFor(e.Key, e.Code) == 0 && !e.Repeat {
				resetDrag()
			}
		case ui.InputKeyUp:
			if e.Code == ui.CodeShiftLeft || e.Code == ui.CodeShiftRight {
				resetDrag()
			}
		case ui.InputCompose:
			composing = e.Text != ""
		case ui.InputText:
			composing = false
		}
	}).OnFocusLeave(func() {
		composing = false
		resetDrag()
	})
	return view.OnKey(func(e ui.KeyEvent) bool {
		key := enterFor(e.Key, e.Code)
		copyMods := e.Mods == 0 || e.Mods == ui.Shift && shiftDrag
		if key == 0 || e.Repeat || !copyMods || !a.data.Settings.EnterCopy || composing ||
			a.current.Peek() != t || a.modal.Peek() || a.openMenus > 0 || a.closing {
			return a.shortcut(e.Mods, e.Key)
		}
		text, selected := terminalSelection(t.term, nil)
		if !selected {
			return false
		}
		a.terminalEnter.held |= key
		a.terminalEnter.text = key
		if text == "" {
			a.notice.Set(failure(a.tr("无法提取选区内容", "Could not read selected text")))
			return true
		}
		a.c.WriteClipboardThen(text, func(err error) {
			if err != nil {
				a.notice.Set(failure(a.tr("无法写入剪贴板", "Could not write to the clipboard")))
				return
			}
			if _, cleared := terminalSelection(t.term, &text); cleared {
				t.term.Feed(nil) // request a redraw without adding any output
			}
		})
		return true
	})
}
