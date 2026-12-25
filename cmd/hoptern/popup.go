package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Native edit roles dispatch through the focused terminal's TextClient,
// including its clipboard and multi-line paste policy.
func (a *app) terminalMenu(t *tab) {
	a.bindTerminalMenu(t, func(menu *mygo.Menu) {
		if a.w != nil {
			menu.Popup(a.w)
		}
	})
}

func (a *app) bindTerminalMenu(t *tab, present func(*mygo.Menu)) {
	view, term := t.view, t.term
	show := func() {
		a.post(func() {
			if a.current.Peek() != t || a.modal.Peek() || !a.liveTab(t) || t.view != view || !view.Valid() {
				return
			}
			view.Focus()
			present(a.terminalPopup(t))
		})
	}
	if !a.data.Settings.RightPaste {
		view.ContextMenu(func(*ui.Menu) { show() })
		return
	}
	// MyGo runs OnMenuPress before the terminal's context handler. That
	// handler bypasses mouse reporting with Shift, but would still paste.
	// Choose the action on every press so an ordinary click keeps MyGo's
	// mouse tracking, selection clearing and guarded clipboard handling.
	view.OnMenuPress(func(ui.Point) {
		if a.c.Modifiers()&ui.Shift == 0 {
			term.SetRightClick(terminal.RightClickPaste)
			return
		}
		term.SetRightClick(terminal.RightClickIgnore)
		show()
	})
}

func (a *app) terminalPopup(t *tab) *mygo.Menu {
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: a.tr("复制", "Copy"), Role: mygo.RoleCopy},
		{Label: a.tr("粘贴", "Paste"), Role: mygo.RolePaste},
		{Label: a.tr("全选", "Select all"), Role: mygo.RoleSelectAll},
		mygo.Separator(),
		{Label: a.tr("查找", "Find") + "    " + a.keyText("find"), Click: func(*mygo.MenuItem, *mygo.Window) {
			a.post(func() {
				if a.current.Peek() == t && !a.modal.Peek() {
					t.openFind()
				}
			})
		}},
	})
	if t.local == nil {
		if _, ok := a.saved(t.p.ID); ok {
			menu.Append(mygo.Separator(), &mygo.MenuItem{Label: a.tr("打开文件管理", "Open file manager"), Click: func(*mygo.MenuItem, *mygo.Window) {
				a.post(func() {
					if a.current.Peek() == t && !a.modal.Peek() {
						a.filesFromTerminal(t)
					}
				})
			}})
		}
	}
	a.nativePaneMenu(menu, t)
	return menu
}
