package main

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Both backends deliver KeyEnter with a distinct code for the keypad.
// The window owns a consumed press since its release can go to another tab.
// A fresh press always replaces stale state (release outside the window).
type enterKeys struct {
	main, keypad bool
	text         *bool // which press can still produce Enter text
}

func (k *enterKeys) held(e ui.KeyEvent) *bool {
	if e.Code == ui.CodeNumpadEnter {
		return &k.keypad
	}
	if e.Key == ui.KeyEnter || e.Code == ui.CodeEnter {
		return &k.main
	}
	return nil
}

type terminalInput struct {
	terminalClient
	a         *app
	tab       *tab
	composing bool
}

func (a *app) terminalView(t *tab) ui.Element {
	view := terminal.View(t.term)
	input := &terminalInput{terminalClient: mountedTerminalClient(t.term), a: a, tab: t}
	return view.TextClient(input).OnKey(input.keyDown)
}

func (in *terminalInput) keyDown(e ui.KeyEvent) bool {
	a, t := in.a, in.tab
	keys := &a.terminalEnter
	held := keys.held(e)
	if held == nil {
		return a.shortcut(e.Mods, e.Key)
	}
	keys.text = nil
	if e.Repeat {
		if *held {
			keys.text = held
			return true
		}
		return a.shortcut(e.Mods, e.Key)
	}
	*held = false
	if e.Mods != 0 || !a.data.Settings.EnterCopy || in.composing || a.current.Peek() != t || a.modal.Peek() || a.openMenus > 0 || a.closing {
		return a.shortcut(e.Mods, e.Key)
	}
	text := in.PrimarySelectionText()
	if text == "" {
		return false
	}
	*held = true
	keys.text = held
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
}

func (in *terminalInput) KeyReleased(e ui.KeyEvent) bool {
	keys := &in.a.terminalEnter
	if held := keys.held(e); held != nil && *held {
		*held = false
		if keys.text == held {
			keys.text = nil
		}
		return true
	}
	return in.terminalClient.KeyReleased(e)
}

func (in *terminalInput) InsertText(text string, replace bool, from, to int) {
	keys := &in.a.terminalEnter
	if !in.composing && keys.text != nil && (text == "\r" || text == "\n" || text == "\r\n") {
		return
	}
	keys.text = nil
	in.composing = false
	in.terminalClient.InsertText(text, replace, from, to)
}

func (in *terminalInput) Compose(text string, caret int, replace bool, from, to int) {
	in.composing = text != ""
	in.terminalClient.Compose(text, caret, replace, from, to)
}

func (in *terminalInput) EndComposition() {
	in.composing = false
	in.terminalClient.EndComposition()
}
