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
	// GTK clears MyGo's repeat tracking on blur. Only backend evidence
	// can distinguish a resumed hold from a fresh press after a lost up.
	resumed enterKey
}

func (k *enterKeys) takeKey(key enterKey, down, repeat bool) bool {
	if key == 0 {
		return false
	}
	owned := k.held&key != 0
	if down {
		k.text = 0
		if owned && (repeat || k.resumed&key != 0) {
			k.resumed &^= key // the backend tracks repeats again after this down
			k.text = key
			return true
		}
	}
	k.held &^= key
	k.text &^= key
	k.resumed &^= key
	return owned && !down
}

func (a *app) terminalView(t *tab) ui.Element {
	view := terminal.View(t.term)
	client := mountedTerminalClient(t.term)
	composing := false
	view.ObserveInput(func(e ui.InputEvent) {
		switch e.Kind {
		case ui.InputCompose:
			composing = e.Text != ""
		case ui.InputText:
			composing = false
		}
	}).OnFocusLeave(func() { composing = false })
	return view.OnKey(func(e ui.KeyEvent) bool {
		key := enterFor(e.Key, e.Code)
		if key == 0 || e.Repeat || e.Mods != 0 || !a.data.Settings.EnterCopy || composing ||
			a.current.Peek() != t || a.modal.Peek() || a.openMenus > 0 || a.closing {
			return a.shortcut(e.Mods, e.Key)
		}
		text := client.PrimarySelectionText()
		if text == "" {
			return false
		}
		a.terminalEnter.held |= key
		a.terminalEnter.text = key
		a.c.WriteClipboardThen(text, func(err error) {
			if err != nil {
				a.notice.Set(failure(a.tr("无法写入剪贴板", "Could not write to the clipboard")))
				return
			}
			if clearCopiedSelection(t.term, text) {
				t.term.Feed(nil) // request a redraw without adding any output
			}
		})
		return true
	})
}
