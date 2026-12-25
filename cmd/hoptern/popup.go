package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Native edit roles dispatch through the focused terminal's TextClient,
// including its clipboard and multi-line paste policy.
func (a *app) terminalMenu(t *tab) {
	if a.w == nil || a.data.Settings.RightPaste {
		return
	}
	t.view.ContextMenu(func(*ui.Menu) {
		a.post(func() {
			if a.current.Peek() != t || a.modal.Peek() {
				return
			}
			t.view.Focus()
			a.terminalPopup(t).Popup(a.w)
		})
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
