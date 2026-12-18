package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/assets"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func pair(light, dark string) s.Color { return s.LightDark(s.Hex(light), s.Hex(dark)) }

var (
	bg       = pair("#FAFBFC", "#181B20")
	side     = pair("#F4F5F7", "#20242B")
	bar      = pair("#E9ECF0", "#282D35")
	border   = pair("#D5DAE2", "#363C46")
	fg       = pair("#344153", "#D7DCE4")
	muted    = pair("#667281", "#909BA9")
	selected = pair("#DCE7F5", "#344257")
	accent   = pair("#3C6AA6", "#85A9DA")
	danger   = pair("#B84444", "#E18585")
	success  = pair("#31845C", "#76BC98")
	icons    = map[string]*ui.SVG{}
)

func icon(name string, n int) ui.Element {
	if icons[name] == nil {
		file := "icons/" + name + ".svg"
		if name == "hoptern" {
			file = "brand/hoptern.svg"
		}
		b, _ := assets.Files.ReadFile(file)
		icons[name] = ui.MustParseSVG(b)
	}
	if name == "hoptern" {
		return ui.Image(icons[name]).Style(s.Width(n), s.Height(n), s.NoShrink(true))
	}
	return ui.Icon(icons[name]).Style(s.Width(n), s.Height(n), s.NoShrink(true))
}

func tool(name, label string, n int, click func()) {
	ui.Box().Style(s.Width(n+12), s.Height(n+12), s.Align(s.Center), s.Justify(s.Center), s.Radius(4), s.Hover(s.Background(selected)), s.Cursor(s.CursorPointer), s.NoShrink(true)).Tooltip(label).OnClick(click).Children(func() { icon(name, n) })
}

func (a *app) mount() {
	a.c = ui.Current()
	a.sidebar = ui.NewSignal(true)
	a.modal = ui.NewSignal(false)
	a.theme = ui.NewSignal[*ui.Theme](nil)
	a.current = ui.NewSignal[*tab](nil)
	a.language = ui.NewSignal("")
	a.selected = ui.NewSignal("")
	a.query = ui.NewSignal("")
	a.quick = ui.NewSignal("")
	a.notice = ui.NewSignal("")
	a.revision = ui.NewSignal(0)
	a.treeRev = ui.NewSignal(0)
	a.jobs.Go(a.writer)
	a.preferences()
	width := ui.NewSignal(float32(248))
	ui.Themed(func() *ui.Theme {
		if t := a.theme.Get(); t != nil {
			return t
		}
		return a.c.Theme().WithAccent(accent)
	}).OnKey(func(e ui.KeyEvent) bool { return a.shortcut(e.Mods, e.Key) }).Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(bg), s.FontSize(13), s.TextColor(fg)).Children(func() {
		ui.DynamicOn(a.language.Get, func(string) {
			a.menus()
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(44), s.Height(s.Fill), s.Background(bar), s.PaddingY(8), s.Gap(12), s.Align(s.Center)).Children(func() {
					icon("hoptern", 28).Tooltip("Hoptern")
					tool("server", a.tr("连接", "Connections"), 20, func() { a.sidebar.Set(!a.sidebar.Peek()) })
					ui.Box().Style(s.Grow(1))
					tool("settings", a.tr("设置", "Settings"), 20, a.settings)
				})
				ui.Show(a.sidebar, func() {
					ui.Split(width, a.tree, a.workspace).Limits(ui.SplitLimits{FirstMin: 190, SecondMin: 220}).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
				}, a.workspace)
			})
			a.status()
		})
		a.dialogHost()
	})
}

func (a *app) quickConnect() {
	p, e := profile.Parse(a.quick.Peek())
	a.quick.Set("")
	if e != nil {
		a.notice.Set(a.tr("地址格式错误", "Invalid SSH address"))
		return
	}
	a.notice.Set("")
	a.editor(p)
}

func (a *app) tree() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(side), s.Gap(8), s.PaddingX(8)).Children(func() {
		ui.Row().Style(s.Height(36), s.Align(s.Center)).Children(func() {
			ui.Text(a.tr("连接", "Connections")).Style(s.FontWeight(s.Bold), s.Grow(1))
			tool("plus", a.tr("新建连接", "New connection"), 16, func() { a.editor(profile.Profile{}) })
			ui.Dynamic(func() {
				a.treeRev.Get()
				id := a.selected.Get()
				for _, p := range a.data.Profiles {
					if p.ID == id {
						tool("pencil", a.tr("编辑", "Edit")+" · "+p.Name, 16, func() { a.editor(p) })
						tool("trash-2", a.tr("删除", "Delete")+" · "+p.Name, 16, func() { a.remove(p) })
					}
				}
			})
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
			a.search = ui.TextInput(a.query).Placeholder(a.tr("查找连接", "Find connections")).Search().Style(s.Grow(1), s.MinWidth(0))
			tool("search", a.tr("查找连接", "Find connections"), 16, a.find)
		})
		ui.Column().Style(s.Overflow(s.Scroll), s.Grow(1), s.Width(s.Fill)).Children(func() {
			ui.Dynamic(func() {
				a.treeRev.Get()
				q := strings.ToLower(a.query.Get())
				list := slices.Clone(a.data.Profiles)
				slices.SortStableFunc(list, func(p, r profile.Profile) int { return strings.Compare(p.Group, r.Group) })
				shown := map[string]bool{}
				for _, p := range list {
					if !strings.Contains(strings.ToLower(p.Name+" "+p.Host+" "+p.User+" "+p.Group), q) {
						continue
					}
					depth := 0
					hidden := false
					prefix := ""
					for _, part := range strings.Split(p.Group, "/") {
						if part == "" {
							continue
						}
						prefix += "/" + part
						path := prefix
						folded := a.folds[path] && q == ""
						if !shown[path] {
							shown[path] = true
							ui.Row().Style(s.Align(s.Center), s.Height(28), s.Gap(5), s.PaddingLeft(4+depth*12), s.Hover(s.Background(bar))).OnClick(func() { a.folds[path] = !folded; bump(a.treeRev) }).Children(func() {
								if folded {
									icon("chevron-right", 16)
								} else {
									icon("chevron-down", 16)
								}
								icon("folder", 16)
								ui.Text(part)
							})
						}
						if folded {
							hidden = true
							break
						}
						depth++
					}
					if !hidden {
						a.node(p, depth)
					}
				}
			})
		})
	})
}

func (a *app) remove(p profile.Profile) {
	a.ask(a.tr("删除连接档案？", "Delete saved profile?")+"\n"+p.Name, a.tr("删除", "Delete"), func() {
		a.data = a.data.With(p, true)
		a.selected.Set("")
		a.save()
	}, nil)
}

func (a *app) node(p profile.Profile, depth int) {
	open := func() { a.open(p, nil) }
	ui.Row().Style(s.Height(28), s.Width(s.Fill), s.PaddingRight(7), s.Align(s.Center), s.Gap(6), s.Radius(4), s.Background(func() s.Color {
		if a.selected.Get() == p.ID {
			return selected
		}
		return side
	}), s.Hover(s.Background(bar))).Tooltip(p.User + "@" + p.Host).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			a.selected.Set(p.ID)
			if ev.Button == 0 && ev.Clicks == 2 {
				open()
			}
		}
	}).ContextMenu(func(m *ui.Menu) {
		m.Item(a.tr("新终端", "New terminal")).OnClick(open)
		m.Item(a.tr("编辑", "Edit")).OnClick(func() { a.editor(p) })
		m.Separator()
		m.Item(a.tr("断开档案全部连接", "Disconnect all profile sessions")).OnClick(func() { a.requestDisconnect(p) })
		m.Separator()
		m.Item(a.tr("删除", "Delete")).OnClick(func() { a.remove(p) })
	}).Children(func() {
		ui.Box().Style(s.Width(2), s.Height(16), s.NoShrink(true), s.MarginRight(depth*12), s.Background(func() s.Color {
			if t := a.current.Get(); t != nil && t.p.ID == p.ID {
				return accent
			}
			return s.Transparent
		}))
		icon("server", 16)
		ui.Text(p.Name).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		ui.Show(func() bool {
			a.revision.Get()
			a.treeRev.Get()
			for _, t := range a.tabs {
				if t.p.ID == p.ID && t.term != nil && !t.failed.Get() {
					return true
				}
			}
			return false
		}, func() { ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(4), s.Background(success)) })
	})
}

// Preserve a usable close target on the selected tab even in a narrow strip.
func tabWidths(space float32, count int) (active, other float32) {
	if count < 1 || space <= 0 {
		return 0, 0
	}
	equal := min(float32(200), space/float32(count))
	if count == 1 || equal >= 76 {
		return equal, equal
	}
	active = min(float32(76), space*.6)
	return active, (space - active) / float32(count-1)
}

func (a *app) tabStrip() {
	strip := ui.Row().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.Height(s.Fill))
	size := strip.Size()
	strip.Children(func() {
		ui.Dynamic(func() {
			a.revision.Get()
			active, other := tabWidths(size.Get().Width, len(a.tabs))
			current := a.current.Get()
			for i, t := range a.tabs {
				width := other
				if t == current {
					width = active
				}
				a.tabButton(t, i+1, width, t == current, i+1 < len(a.tabs))
			}
		})
	})
	ui.Show(func() bool {
		a.revision.Get()
		return len(a.tabs) > 1 && size.Get().Width < float32(len(a.tabs))*76
	}, func() {
		a.menuTool("chevron-down", a.tr("所有标签", "All tabs")).PopoverMenuButton(func(m *ui.Menu) {
			for i, t := range a.tabs {
				m.Item(fmt.Sprintf("%d  %s", i+1, t.description())).Radio(t == a.current.Peek()).OnClick(func() { a.current.Set(t) })
			}
		})
	})
}

func (a *app) menuTool(name, label string) ui.Element {
	return ui.Themed(a.menuTheme).Style(s.Background(s.Transparent), s.TextColor(fg), s.Width(28), s.Height(28), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(4), s.Hover(s.Background(selected))).Tooltip(label).Children(func() { icon(name, 16) })
}

func (a *app) tabButton(t *tab, position int, width float32, active, divider bool) {
	row := ui.Row().Style(s.Width(s.Px(width)), s.Height(34), s.Align(s.Center), s.Overflow(s.Clip))
	if active {
		row.Style(s.Background(s.Palette.Background), s.BorderWidth(2, 0, 0, 0), s.BorderColor(accent))
	} else {
		row.Style(s.Hover(s.Background(selected)))
	}
	hover := ui.NewSignal(false)
	held := ui.NewSignal(false)
	row.OnDrop(func(from *tab, _ ui.Point) {
		if moveTab(a.tabs, from, t) {
			bump(a.revision)
		}
	}).ContextMenu(func(m *ui.Menu) { a.tabMenu(m, t) }).OnHover(hover.Set).Children(func() {
		title := t.description()
		ui.Row().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip)).Tooltip(title).Drag(t).OnPointer(func(e ui.PointerEvent) {
			// A direct press can precede the first hover frame. Keep the
			// switch target stable until release or drag cancellation.
			if e.Kind == ui.PointerPress {
				held.Set(true)
			}
			if e.Kind == ui.PointerRelease || e.Kind == ui.PointerCancel {
				held.Set(false)
			}
		}).OnClick(func() { a.current.Set(t) }).Children(func() {
			if width >= 110 {
				icon("terminal", 16).Style(s.MarginLeft(8))
			}
			if width < 70 {
				ui.Text(fmt.Sprint(position)).Style(s.NoWrap(true))
			} else {
				ui.Text(t.name()).Style(s.PaddingLeft(5), s.SingleLine(true))
				if t.ordinal > 1 {
					ui.Text(fmt.Sprintf(" · %d", t.ordinal)).Style(s.NoShrink(true), s.NoWrap(true))
				}
				ui.Box().Style(s.Grow(1))
			}
		})
		// Below 48 DIP the whole inactive tab remains a switch target.
		if active || width >= 48 {
			ui.Show(func() bool { return active || width >= 96 || !held.Get() && (hover.Get() || row.FocusWithin()) }, func() {
				closeTab := func() { a.closeTab(t) }
				ui.Box().Style(s.Width(24), s.Height(24), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(4), s.Hover(s.Background(selected))).Focusable().Tooltip(a.tr("关闭标签", "Close tab")).OnClick(closeTab).OnKey(func(e ui.KeyEvent) bool {
					if e.Key == ui.KeyEnter || e.Key == ui.KeySpace {
						closeTab()
						return true
					}
					return false
				}).Children(func() { icon("x", 16) })
			})
		}
		if divider && !active {
			ui.Box().Style(s.Width(1), s.Height(18), s.Background(border))
		}
	})
}

func (a *app) workspace() {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(bg)).Children(func() {
		ui.Row().Style(s.Height(34), s.Align(s.Center), s.Background(bar), s.Width(s.Fill), s.BorderColor(border)).Children(func() {
			a.tabStrip()
			ui.Box().Style(s.Width(1), s.Height(18), s.MarginX(6), s.Background(border), s.NoShrink(true))
			ui.Dynamic(func() {
				if t := a.current.Get(); t != nil {
					if t.failed.Get() {
						tool("refresh-cw", a.tr("重连", "Reconnect"), 16, func() { a.reopen(t, true) })
					}
					a.menuTool("ellipsis", a.tr("更多", "More")).PopoverMenuButton(func(m *ui.Menu) { a.tabMenu(m, t) })
				}
			})
			a.menuTool("plus", a.tr("新建", "New")).Label(a.tr("新建", "New")).PopoverMenuButton(a.newMenu)
		})
		ui.Dynamic(func() {
			a.revision.Get()
			t := a.current.Get()
			if t == nil {
				a.welcome()
				return
			}
			if t.term != nil {
				// Handle workspace keys before the terminal records a pending key.
				// A tab switch may deliver the release to a different view.
				t.view = terminal.View(t.term).OnKey(func(e ui.KeyEvent) bool { return a.shortcut(e.Mods, e.Key) }).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
				t.view.Focus()
			} else {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(12), s.Padding(20)).Children(func() {
					ui.Text(t.state)
					ui.Show(t.failed, func() { ui.Button(a.tr("重连", "Reconnect")).OnClick(func() { a.reopen(t, true) }) })
				})
			}
		})
	})
}

func (a *app) welcome() {
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
		icon("hoptern", 64)
		ui.Text("Hoptern").Style(s.FontWeight(s.Bold), s.FontSize(26))
		ui.Text("Lightweight SSH Workspace").Style(s.TextColor(muted))
		ui.Row().Style(s.Width(380), s.MaxWidth(s.Percent(94)), s.Gap(8)).Children(func() {
			ui.TextInput(a.quick).Placeholder("user@host:port").OnSubmit(a.quickConnect).Style(s.Grow(1), s.MinWidth(0)).Focus()
			ui.PrimaryButton(a.tr("快速连接", "Quick connect")).OnClick(a.quickConnect)
		})
		ui.Button(a.tr("新建连接", "New connection")).OnClick(func() { a.editor(profile.Profile{}) })
	})
}

func (a *app) status() {
	ui.Row().Style(s.Height(24), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.PaddingX(10), s.Gap(10), s.FontSize(12), s.Background(bar)).Children(func() {
		ui.Text(func() string {
			t := a.current.Get()
			if t == nil {
				return "Hoptern   ·   v0.1.0 M2"
			}
			if t.local != nil {
				return t.state.Get()
			}
			return t.state.Get() + "   " + endpoint(t.p)
		}).Style(s.Grow(1), s.SingleLine(true))
		ui.Text(a.notice).Style(s.TextColor(danger))
		ui.Text(func() string {
			a.treeRev.Get()
			t := a.current.Get()
			if t == nil {
				return fmt.Sprintf("UI  %d%%", a.data.Settings.Zoom)
			}
			return fmt.Sprintf("UTF-8    %s    %d pt", t.size.Get(), t.points)
		})
	})
}

func (a *app) tabMenu(m *ui.Menu, t *tab) {
	m.Item(a.tr("复制当前会话", "Duplicate session")).OnClick(func() { a.reopen(t, false) })
	if t.local == nil {
		if _, ok := a.saved(t.p.ID); !ok {
			m.Item(a.tr("另存为档案", "Save as profile")).OnClick(func() { a.saveTemporary(t) })
		}
		if !t.failed.Peek() {
			m.Item(a.tr("断开主机", "Disconnect host") + " · " + endpoint(t.p)).OnClick(func() { a.confirmDisconnect(t.p.ID, t) })
		}
	}
	m.Item(a.tr("关闭标签", "Close tab")).OnClick(func() { a.closeTab(t) })
}

// Move to the destination index. Active tab and session numbers use identity.
func moveTab(tabs []*tab, from, to *tab) bool {
	i, j := slices.Index(tabs, from), slices.Index(tabs, to)
	if i < 0 || j < 0 || i == j {
		return false
	}
	if i < j {
		copy(tabs[i:j], tabs[i+1:j+1])
	} else {
		copy(tabs[j+1:i+1], tabs[j:i])
	}
	tabs[j] = from
	return true
}
