package main

import (
	"errors"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func (a *app) ctrlWPreference(enabled *ui.Signal[bool]) {
	formRow("", func() {
		ui.Checkbox(enabled, a.tr("同时使用 Ctrl+W 关闭当前标签", "Also use Ctrl+W to close the current tab"))
	})
	formRow("", func() {
		ui.Text(a.tr("启用后，Bash 无法用 Ctrl+W 删除前一个单词。", "When enabled, Ctrl+W no longer deletes the previous word in Bash.")).Style(s.TextColor(formHint), s.Shrink(1))
	})
}

// Ctrl+W applies in both command scopes. Validate the effective bindings
// on preference changes and imports, without adding a second stored command.
func validateSettingsKeys(pref profile.Settings) error {
	if pref.CloseWithCtrlW {
		for _, cmd := range allCommands {
			k := binding(pref.Keys, cmd)
			if k.Mods == ui.Ctrl && k.Key == ui.KeyW {
				return errors.New("Ctrl+W shortcut conflict")
			}
		}
	}
	return validateKeys(pref.Keys)
}

func (a *app) closeShortcut(t *tab, e ui.KeyEvent, composing bool) bool {
	k := &a.terminalEnter
	if k.inMenu != nil && k.inMenu() || k.drawnMenu != nil && k.drawnMenu() {
		return false
	}
	if a.c.FocusTakesText() && (t == nil || t.term == nil || !t.view.FocusWithin()) {
		return false
	}
	if composing || e.Repeat || t == nil {
		return true
	}
	// Closing changes the focused receiver before the release arrives.
	if enter := enterFor(e.Key, e.Code); enter != 0 {
		k.held |= enter
		k.text = enter
	} else {
		k.own(e.Key, e.Code)
	}
	a.closeTab(t)
	return true
}
