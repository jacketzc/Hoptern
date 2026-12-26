package main

import (
	"fmt"
	"os"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *app) fileGap() float32 {
	if a.islands.Get() {
		return islandGap
	}
	return 1
}

func (a *app) styleFileSplit(split *ui.SplitElement) {
	split.Style(s.Width(s.Fill), s.Background(border), s.When(a.islands.Get, s.Background(bar)))
	ui.Effect(func() { split.Gap(a.fileGap()) })
}

func (a *app) fileView(t *tab) ui.Element {
	page := ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.When(a.islands.Get, s.Background(bar)))
	size := page.Size()
	return page.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(side), s.Overflow(s.Clip),
			s.When(a.islands.Get, s.Radius(islandRadius), s.MarginBottom(islandGap))).Children(func() {
			ui.Row().Style(s.Height(32), s.NoShrink(true), s.PaddingX(8), s.Align(s.Center), s.Gap(6),
				s.When(a.islands.Get, s.Height(42), s.PaddingX(10)),
				s.When(func() bool { return size.Get().Height < 300 }, s.Height(28))).Children(func() {
				icon("server", 16)
				ui.Text(endpoint(t.p)).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				ui.Button(a.tr("打开终端", "Open terminal")).OnClick(func() { a.fileTerminal(t, "") })
				a.menuTool("ellipsis", a.tr("编辑副本", "Edit copies")).PopoverMenuButton(func(m *ui.Menu) { a.editMenu(m, t) }, a.menuOptions())
				ui.Text(t.state).Style(s.SingleLine(true)).Tooltip(t.state)
				ui.Show(t.failed, func() { tool("refresh-cw", a.tr("重连", "Reconnect"), 16, func() { a.reconnectFiles(t) }) })
			})
			// Long drop notes scroll within the preview. Reserve both bars,
			// gaps and a compact file pane below the confirmation actions.
			preview := ui.NewScrollState()
			ui.Column().TrackScroll(preview).Style(s.Width(s.Fill), s.Overflow(s.Scroll), s.MaxHeight(func() float32 {
				return max(44, size.Get().Height-170)
			})).Children(func() { a.uploadPreview(t, func() bool { return size.Get().Height < 270 || preview.MaxY() > 0 }) })
		})
		a.transferQueue(t, false)
	})
}

func (a *app) filePair(t *tab) {
	f := t.files
	ui.DynamicOn(f.maximized.Get, func(only *filePane) {
		if only != nil {
			a.filePaneView(t, only)
			return
		}
		split := ui.SplitPercent(f.split, func() { a.filePaneView(t, f.local) }, func() { a.filePaneView(t, f.remote) }).
			Reset(50).Limits(ui.SplitLimits{FirstMin: 100, SecondMin: 100})
		split.Style(s.Height(s.Fill))
		a.styleFileSplit(split)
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

// At maximum zoom keep a 28 DIP file row and 2 DIP drop border.
// Compact tools use 28 DIP, headings 16, status and parent navigation
// 14 each. At 44 DIP only navigation and the file row fit.
type filePaneSize struct{ ui.Reader[ui.Size] }

func (p filePaneSize) width() int      { return int(p.Get().Width) - 2 }
func (p filePaneSize) compact() bool   { return p.Get().Height < 180 }
func (p filePaneSize) hideTools() bool { return p.Get().Height < 88 }

func (a *app) filePaneView(t *tab, p *filePane) {
	title, action := a.tr("本地", "Local"), "upload"
	if p.remote {
		title, action = a.tr("远程", "Remote"), "download"
	}
	verb := a.transferVerb(p)
	send := func() { a.transferSelection(t, p) }
	islands := func() bool { return a.islands != nil && a.islands.Get() }
	pane := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip), s.Background(bg),
		s.When(islands, s.Background(side), s.Radius(islandRadius)))
	a.fileDropTarget(pane, t, p, "")
	size := filePaneSize{pane.Size()}
	// Share one row with the address at high zoom. Keep the same input
	// and table mounted so their focus, selection and offsets survive.
	width := func() int {
		if size.compact() {
			return size.width() / 2
		}
		return size.width()
	}
	controls := func() {
		ui.Row().Style(s.Height(36), s.NoShrink(true), s.Background(side), s.PaddingX(3), s.Align(s.Center), s.When(islands, s.PaddingX(9)),
			s.When(size.compact, s.Width(s.Percent(50)), s.MinWidth(56), s.Height(28), s.PaddingX(0))).Children(func() {
			ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontWeight(s.Bold))
			ui.Show(func() bool { return width() >= 340 }, func() {
				tool("arrow-left", a.tr("后退", "Back"), 16, func() { a.fileHistory(t, p, -1) })
				tool("arrow-right", a.tr("前进", "Forward"), 16, func() { a.fileHistory(t, p, 1) })
			})
			ui.Show(func() bool { return width() >= 190 }, func() {
				ui.Show(p.hasParent, func() {
					tool("arrow-up", a.parentLabel(), 16, func() { a.fileParent(t, p) })
				})
				tool("refresh-cw", a.tr("刷新", "Refresh"), 16, func() { a.readFiles(t, p, p.dir) })
			})
			ui.Show(func() bool { return width() >= 300 }, func() {
				a.menuTool("star", a.tr("收藏", "Favorites")).PopoverMenuButton(func(m *ui.Menu) { a.filePlacesMenu(m, t, p) }, a.menuOptions())
			})
			ui.Show(func() bool { return width() >= 390 }, func() {
				tool("square", a.tr("最大化或还原", "Maximize or restore"), 16, func() { t.files.togglePane(p) })
			})
			ui.Show(func() bool { return width() >= 270 }, func() { ui.Button(verb).OnClick(send) }, func() { tool(action, verb, 16, send) })
			a.menuTool("ellipsis", a.tr("文件操作", "File actions")).PopoverMenuButton(func(m *ui.Menu) { a.fileMenu(m, t, p, size.width()) }, a.menuOptions())
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Gap(4), s.When(islands, s.PaddingX(7), s.PaddingBottom(3)),
			s.When(size.compact, s.Width(0), s.Grow(1), s.Height(28), s.Padding(0))).Children(func() {
			p.addressBox = ui.TextInput(p.address).OnSubmit(func() {
				a.readFiles(t, p, p.address.Peek())
				p.table.Focus()
			}).Style(s.Width(0), s.MinWidth(0), s.Grow(1))
			p.addressBox.OnShortcut(0, ui.KeyEscape, func() { p.address.Set(p.dir); p.table.Focus() })
			// fileFilter uses the dialog when there is no mounted input.
			ui.Show(func() bool { return !size.hideTools() && size.width() >= 240 }, func() {
				p.filterBox = ui.TextInput(p.filter).Placeholder(a.tr("筛选", "Filter")).Search().OnChange(func() { a.projectFiles(t, p) }).OnSubmit(func() { p.table.Focus() }).Style(s.Width(s.Percent(35)), s.MinWidth(0))
				p.filterBox.OnShortcut(0, ui.KeyEscape, func() { p.filter.Set(""); a.projectFiles(t, p); p.table.Focus() })
			})
		})
	}
	pane.Children(func() {
		ui.Column().Hidden(size.hideTools).Style(s.Width(s.Fill), s.NoShrink(true),
			s.When(size.compact, s.Direction(s.Horizontal))).Children(controls)
		a.fileTable(t, p, size)
		ui.Text(func() string {
			if msg := p.status.Get(); msg != "" {
				return fileText(msg)
			}
			return fmt.Sprintf(a.tr("%d 项 · 已选 %d", "%d items · %d selected"), len(p.rows.Get()), p.selected.Len())
		}).Hidden(func() bool { return p.hasParent() && size.Get().Height < 58 }).Style(s.Height(20), s.NoShrink(true), s.FontSize(12), s.SingleLine(true), s.PaddingX(6), s.When(islands, s.PaddingX(9), s.Height(24)),
			s.When(size.compact, s.Height(14), s.FontSize(11))).Tooltip(p.status)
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
		id := ""
		switch {
		case e.Mods == ui.Ctrl && e.Key == ui.KeyR:
			id = "refresh"
		case e.Mods == 0 && e.Key == ui.KeyBackspace:
			id = "parent"
		case e.Mods == 0 && e.Key == ui.KeyF7:
			id = "mkdir"
		default:
			for _, cmd := range fileCommands {
				if k := binding(a.data.Settings.Keys, cmd); k.Key == e.Key && k.Mods == e.Mods {
					id = cmd.id
					break
				}
			}
		}
		switch id {
		case "refresh":
			a.readFiles(t, p, p.dir)
		case "parent":
			a.fileParent(t, p)
		case "back":
			a.fileHistory(t, p, -1)
		case "forward":
			a.fileHistory(t, p, 1)
		case "transfer":
			a.transferSelection(t, p)
		case "hidden":
			a.toggleHidden(t, p)
		case "address":
			p.addressBox.Focus()
			// A hidden toolbar keeps its address input mounted but cannot take focus.
			if !p.addressBox.FocusWithin() {
				a.fileInput(a.tr("地址栏", "Address"), p.address.Peek(), func(dir string) {
					a.readFiles(t, p, dir)
				})
			}
		case "filter":
			a.fileFilter(t, p)
		case "delete", "rename", "properties", "mkdir", "move":
			a.fileAction(t, p, id)
		default:
			return false
		}
		return true
	}
	return false
}
