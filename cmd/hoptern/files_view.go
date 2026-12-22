package main

import (
	"fmt"
	"os"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *app) fileView(t *tab) ui.Element {
	f := t.files
	return ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Height(32), s.NoShrink(true), s.PaddingX(8), s.Align(s.Center), s.Gap(6), s.Background(side)).Children(func() {
			icon("server", 16)
			ui.Text(endpoint(t.p)).Style(s.Grow(1), s.SingleLine(true))
			ui.Button(a.tr("打开终端", "Open terminal")).OnClick(func() { a.fileTerminal(t, "") })
			a.menuTool("ellipsis", a.tr("编辑副本", "Edit copies")).PopoverMenuButton(func(m *ui.Menu) { a.editMenu(m, t) }, a.menuOptions())
			ui.Text(t.state).Style(s.SingleLine(true)).Tooltip(t.state)
			ui.Show(t.failed, func() { tool("refresh-cw", a.tr("重连", "Reconnect"), 16, func() { a.reconnectFiles(t) }) })
		})
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(f.maximized.Get, func(only *filePane) {
				if only != nil {
					a.filePaneView(t, only)
					return
				}
				ui.SplitPercent(f.split, func() { a.filePaneView(t, f.local) }, func() { a.filePaneView(t, f.remote) }).Reset(50).Limits(ui.SplitLimits{FirstMin: 100, SecondMin: 100}).Style(s.Width(s.Fill), s.Height(s.Fill))
			})
		})
		a.queuePanel(t)
	})
}

func (a *app) filePlacesMenu(m *ui.Menu, t *tab, p *filePane) {
	i := slices.Index(p.favorites, p.dir)
	label := a.tr("添加收藏", "Add favorite")
	if i >= 0 {
		label = a.tr("取消收藏", "Remove favorite")
	}
	dir := p.dir
	m.Item(label).Disabled(!p.ready()).OnClick(func() {
		if dir != p.dir {
			return
		}
		if i >= 0 {
			p.favorites = slices.Delete(p.favorites, i, i+1)
		} else {
			p.favorites = append(p.favorites, dir)
		}
		a.savePlaces(p)
	})
	m.Item(a.tr("主目录", "Home")).OnClick(func() { a.readFiles(t, p, "") })
	if p.remote || os.PathSeparator != '\\' {
		m.Item("/").OnClick(func() { a.readFiles(t, p, "/") })
	} else {
		a.platformPlaces(m, t, p)
	}
	if len(p.favorites) > 0 {
		m.Separator()
	}
	for _, dir := range p.favorites {
		m.Item(fileText(dir)).OnClick(func() { a.readFiles(t, p, dir) })
	}
}

func (a *app) transferVerb(p *filePane) string {
	if p.remote {
		return a.tr("← 下载", "← Download")
	}
	return a.tr("上传 →", "Upload →")
}

func (a *app) filePaneView(t *tab, p *filePane) {
	title, action := a.tr("本地", "Local"), "upload"
	if p.remote {
		title, action = a.tr("远程", "Remote"), "download"
	}
	verb := a.transferVerb(p)
	send := func() { a.transferSelection(t, p) }
	pane := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip))
	a.fileDropTarget(pane, t, p, "")
	size := pane.Size()
	width := func() int { return int(size.Get().Width) - 2 }
	pane.Children(func() {
		ui.Row().Style(s.Height(36), s.NoShrink(true), s.Background(side), s.PaddingX(3), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(s.Grow(1), s.SingleLine(true), s.FontWeight(s.Bold))
			ui.Show(func() bool { return width() >= 340 }, func() {
				tool("arrow-left", a.tr("后退", "Back"), 16, func() { a.fileHistory(t, p, -1) })
				tool("arrow-right", a.tr("前进", "Forward"), 16, func() { a.fileHistory(t, p, 1) })
			})
			ui.Show(func() bool { return width() >= 190 }, func() {
				tool("folder-open", a.tr("上级", "Parent"), 16, func() { a.readFiles(t, p, filePaths(p.remote).Dir(p.dir)) })
				tool("refresh-cw", a.tr("刷新", "Refresh"), 16, func() { a.readFiles(t, p, p.dir) })
			})
			ui.Show(func() bool { return width() >= 300 }, func() {
				a.menuTool("star", a.tr("收藏", "Favorites")).PopoverMenuButton(func(m *ui.Menu) { a.filePlacesMenu(m, t, p) }, a.menuOptions())
			})
			ui.Show(func() bool { return width() >= 390 }, func() {
				tool("square", a.tr("最大化或还原", "Maximize or restore"), 16, func() { t.files.togglePane(p) })
			})
			ui.Show(func() bool { return width() >= 270 }, func() { ui.Button(verb).OnClick(send) }, func() { tool(action, verb, 16, send) })
			a.menuTool("ellipsis", a.tr("文件操作", "File actions")).PopoverMenuButton(func(m *ui.Menu) { a.fileMenu(m, t, p, width()) }, a.menuOptions())
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Gap(4)).Children(func() {
			p.addressBox = ui.TextInput(p.address).OnSubmit(func() {
				a.readFiles(t, p, p.address.Peek())
				p.table.Focus()
			}).Style(s.Width(0), s.MinWidth(0), s.Grow(1))
			p.addressBox.OnShortcut(0, ui.KeyEscape, func() { p.address.Set(p.dir); p.table.Focus() })
			ui.Show(func() bool { return width() >= 240 }, func() {
				p.filterBox = ui.TextInput(p.filter).Placeholder(a.tr("筛选", "Filter")).Search().OnChange(func() { a.projectFiles(t, p) }).OnSubmit(func() { p.table.Focus() }).Style(s.Width(s.Percent(35)), s.MinWidth(0))
				p.filterBox.OnShortcut(0, ui.KeyEscape, func() { p.filter.Set(""); a.projectFiles(t, p); p.table.Focus() })
			})
		})
		a.fileTable(t, p, width)
		ui.Text(func() string {
			if msg := p.status.Get(); msg != "" {
				return fileText(msg)
			}
			return fmt.Sprintf(a.tr("%d 项 · 已选 %d", "%d items · %d selected"), len(p.rows.Get()), p.selected.Len())
		}).Style(s.Height(20), s.NoShrink(true), s.FontSize(12), s.SingleLine(true), s.PaddingX(6)).Tooltip(p.status)
	})
}

func (f *filePage) togglePane(p *filePane) {
	if f.maximized.Peek() == p {
		f.maximized.Set(nil)
	} else {
		f.maximized.Set(p)
	}
}

func (a *app) toggleHidden(t *tab, p *filePane) {
	p.hidden = !p.hidden
	a.projectFiles(t, p)
}

func (a *app) fileKeys(t *tab, e *ui.KeyEvent) bool {
	if t == nil || t.files == nil || t != a.current.Peek() || a.modal.Peek() || a.openMenus > 0 {
		return false
	}
	f := t.files
	for _, p := range []*filePane{f.local, f.remote} {
		if !p.table.FocusWithin() {
			continue
		}
		switch {
		case e.Mods == 0 && e.Key == ui.KeyF5 || e.Mods == ui.Ctrl && e.Key == ui.KeyR:
			a.readFiles(t, p, p.dir)
		case e.Mods == 0 && e.Key == ui.KeyBackspace || e.Mods == ui.Alt && e.Key == ui.KeyUp:
			a.readFiles(t, p, filePaths(p.remote).Dir(p.dir))
		case e.Mods == ui.Alt && e.Key == ui.KeyLeft:
			a.fileHistory(t, p, -1)
		case e.Mods == ui.Alt && e.Key == ui.KeyRight:
			a.fileHistory(t, p, 1)
		case e.Mods == ui.Ctrl && e.Key == ui.KeyEnter:
			a.transferSelection(t, p)
		case e.Mods == ui.Ctrl && e.Key == ui.KeyH:
			a.toggleHidden(t, p)
		case e.Mods == ui.Ctrl && e.Key == ui.KeyL:
			p.addressBox.Focus()
		case e.Mods == ui.Ctrl && e.Key == ui.KeyF:
			a.fileFilter(t, p)
		case e.Mods == 0 && e.Key == ui.KeyDelete:
			a.fileAction(t, p, "delete")
		case e.Mods == 0 && e.Key == ui.KeyF2:
			a.fileAction(t, p, "rename")
		case e.Mods == ui.Alt && e.Key == ui.KeyEnter:
			a.fileAction(t, p, "properties")
		case e.Mods == 0 && e.Key == ui.KeyF7, e.Mods == ui.Ctrl|ui.Shift && e.Key == ui.KeyN:
			a.fileAction(t, p, "mkdir")
		case e.Mods == 0 && e.Key == ui.KeyF6:
			a.fileAction(t, p, "move")
		default:
			return false
		}
		return true
	}
	return false
}
