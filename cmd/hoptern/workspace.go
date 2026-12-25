package main

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/assets"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func pair(light, dark string) s.Color { return s.LightDark(s.Hex(light), s.Hex(dark)) }

// Workspace dimensions are DIPs on both desktops.
const (
	layoutIslands       = "Islands"
	layoutClassic       = "Classic"
	islandGap           = 6
	islandRadius        = 8
	toolbarWidth        = 44
	defaultSidebarWidth = 248
	tabHeight           = 34
	statusHeight        = 24
	treeRowHeight       = 28
	controlRadius       = 4
)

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
	ui.Box().Style(s.Width(n+12), s.Height(n+12), s.Align(s.Center), s.Justify(s.Center), s.Radius(controlRadius), s.Hover(s.Background(selected)), s.Cursor(s.CursorPointer), s.NoShrink(true)).Label(label).Tooltip(label).OnClick(click).Children(func() { icon(name, n) })
}

// activeTool shows a pressed background while its state is true.
func activeTool(name, label string, n int, active *ui.Signal[bool], click func()) {
	ui.Box().Style(
		s.Width(n+12), s.Height(n+12), s.Align(s.Center), s.Justify(s.Center), s.Radius(controlRadius),
		s.Background(s.Transparent), s.Hover(s.Background(selected)), s.Checked(s.Background(selected)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Label(label).Checked(active).Tooltip(label).OnClick(click).Children(func() { icon(name, n) })
}

func (a *app) mount() {
	a.c = ui.Current()
	a.terminalEnter.watchWindow(a.c)
	a.watchQueue()
	layout := a.data.Layout
	if !a.data.Settings.RestoreWindow {
		layout = profile.Layout{}
	}
	if layout.SidebarWidth < 190 || layout.SidebarWidth > 2000 {
		layout.SidebarWidth = defaultSidebarWidth
	}
	if layout.FileSplit < 1 || layout.FileSplit > 99 {
		layout.FileSplit = 50
	}
	a.sidebar = ui.NewSignal(!layout.SidebarHidden)
	a.islands = ui.NewSignal(false)
	a.sidebarWidth = ui.NewSignal(layout.SidebarWidth)
	a.fileSplit = ui.NewSignal(layout.FileSplit)
	a.modal = ui.NewSignal(false)
	a.theme = ui.NewSignal[*ui.Theme](nil)
	a.current = ui.NewSignal[*tab](nil)
	a.language = ui.NewSignal("")
	a.selected = ui.NewSignal("")
	a.query = ui.NewSignal("")
	a.quick = ui.NewSignal("")
	a.notice = ui.NewSignal(message{})
	a.initUpdates()
	a.revision = ui.NewSignal(0)
	a.treeRev = ui.NewSignal(0)
	a.initTreeRows()
	a.jobs.Go(a.writer)
	if len(a.data.Retired) > 0 {
		a.save()
	}
	a.preferences()
	a.runs = map[string]*mappingRun{}
	a.mappingRev = ui.NewSignal(0)
	a.autoMappings("")
	if n := a.pendingTasks(""); n > 0 {
		a.notice.Set(message{text: fmt.Sprintf(a.tr("传输页有 %d 项待处理", "%d pending in Transfers"), n)})
	}
	ui.Themed(func() *ui.Theme {
		if t := a.theme.Get(); t != nil {
			return t
		}
		return a.c.Theme().WithAccent(accent)
	}).Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(bg), s.FontSize(13), s.TextColor(fg)).Children(func() {
		a.windowShortcuts()
		ui.DynamicOn(a.language.Get, func(string) {
			a.menus()
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.When(a.islands.Get, s.Background(bar), s.PaddingY(islandGap), s.PaddingRight(islandGap))).Children(func() {
				ui.Column().KeepFocus().Style(s.Width(toolbarWidth), s.NoShrink(true), s.Height(s.Fill), s.Background(bar), s.PaddingY(8), s.Gap(12), s.Align(s.Center),
					s.When(func() bool { return a.c.Size().Get().Height < 300 }, s.Gap(4), s.PaddingY(4))).Children(func() {
					icon("hoptern", 28).Tooltip("Hoptern")
					activeTool("server", a.tr("连接", "Connections"), 20, a.sidebar, func() { a.sidebar.Set(!a.sidebar.Peek()) })
					tool("network", a.mappingTitle(), 20, func() { a.openMappings("") })
					tool("arrow-up-down", a.tr("传输", "Transfers"), 20, a.openTransfers)
					ui.Box().Style(s.Grow(1))
					tool("settings", a.tr("设置", "Settings"), 20, a.settings)
				})
				a.workspaceSplit()
			})
			a.status()
		})
		a.dialogHost()
	})
}

func (a *app) workspaceSplit() {
	// Keep both panes mounted, including the terminal's input client, find
	// bar and tree scroll container. Gap retains the native splitter handle.
	split := ui.Split(a.sidebarWidth, a.tree, a.workspace).
		Collapsed(func() bool { return !a.sidebar.Get() })
	// Classic exposes one DIP of the usual divider color between the panes.
	split.Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(s.Palette.Border), s.When(a.islands.Get, s.Background(bar)))
	size := split.Size()
	ui.Effect(func() {
		gap := float32(1)
		if a.islands.Get() {
			gap = islandGap
		}
		// At high zoom, let the tree yield before clipping the workspace.
		minTree := min(float32(190), max(0, size.Get().Width-gap-220))
		split.Gap(gap).Limits(ui.SplitLimits{FirstMin: minTree, SecondMin: 220})
	})
}

func (a *app) quickConnect() {
	p, e := profile.Parse(a.quick.Peek())
	a.quick.Set("")
	if e != nil {
		a.notice.Set(failure(a.tr("地址格式错误", "Invalid SSH address")))
		return
	}
	a.notice.Set(message{})
	a.editor(p)
}

func (a *app) tree() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(side), s.Gap(8), s.PaddingX(8),
		s.When(func() bool { return a.c.Size().Get().Width < 470 }, s.PaddingX(6)),
		s.When(a.islands.Get, s.Radius(islandRadius), s.Overflow(s.Clip))).Children(func() {
		ui.Row().Style(s.Height(36), s.Align(s.Center)).Children(func() {
			ui.Text(a.tr("连接", "Connections")).Style(s.FontWeight(s.Bold), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
			tool("folder-plus", a.tr("新建分组", "New group"), 16, func() { a.groupDialog("", "") })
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
		ui.Column().Role(ui.RoleListBox).Style(s.Overflow(s.Scroll), s.Grow(1), s.Width(s.Fill)).OnFileDrop(a.importFiles).Children(func() {
			ui.Dynamic(a.treeContents)
		})
	})
}

func (a *app) remove(p profile.Profile) {
	a.deleteProfiles(map[string]bool{p.ID: true}, "")
}

// cloneProfile opens the new-connection editor prefilled from either a saved
// profile or a virtual ~/.ssh/config host. Generated identities, bindings and
// secrets are never carried over.
func (a *app) cloneProfile(p profile.Profile) {
	q := a.profileCopy(p)
	a.editProfile(q, profileEditorOptions{removedJump: p.JumpID != "" && q.JumpID == ""})
}

func (a *app) profileCopy(p profile.Profile) profile.Profile {
	q := p
	q.Legacy = false
	q.Algorithms = secureAlgorithms(p.Algorithms)
	q.ID = ""
	q.CredentialRef = ""
	q.Binding = ""
	q.Favorite = false
	q.Name = p.Name + " · " + a.tr("副本", "Copy")
	if _, virtual := a.configProfile(p.ID); virtual {
		// The literal group and sshconfig: jump IDs only exist in memory.
		q.Group = ""
		q.JumpID = ""
	}
	return q
}

func (a *app) node(p profile.Profile, depth int, source treeSource) {
	row := treeRow{p.ID, source}
	open := func() { a.open(p, nil) }
	item := ui.Row().Role(ui.RoleOption).Checked(func() bool { return a.selectedRow.Get() == row }).Style(
		s.Height(treeRowHeight), s.Width(s.Fill), s.PaddingRight(7), s.Align(s.Center), s.Gap(6), s.Radius(controlRadius),
		s.Background(side), s.Hover(s.Background(bar)), s.Checked(s.Background(selected)),
	)
	if source == treeProfile && p.ID == a.revealProfileID && p.ID != "" {
		a.revealProfileID = ""
		item.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Center, NearestContainer: true})
	}
	if source != treeSSHConfig {
		item = item.Drag(draggedProfile(p.ID)).OnDrop(func(v draggedProfile, _ ui.Point) { a.profileDrop(v, p.Group, p.ID) })
	}
	hint := p.User + "@" + p.Host
	if p.Method() == "pending" {
		hint = a.tr("双击补充连接信息", "Double-click to finish setup") + " · " + p.Host
	}
	item.Tooltip(hint).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			a.selectedRow.Set(row)
			a.selected.Set(p.ID)
			if ev.Button == 0 && ev.Clicks == 2 {
				open()
			}
		}
	}).ContextMenu(func(m *ui.Menu) {
		m.Item(a.tr("新终端", "New terminal")).OnClick(open)
		m.Item(a.tr("克隆并编辑…", "Clone and edit…")).OnClick(func() { a.cloneProfile(p) })
		m.Item(a.tr("打开文件管理", "Open file manager")).OnClick(func() { a.openFiles(p) })
		m.Item(a.mappingTitle()).OnClick(func() { a.openMappings(p.ID) })
		if source == treeSSHConfig {
			m.Separator()
			m.Item(a.tr("断开全部连接", "Disconnect all sessions")).OnClick(func() { a.requestDisconnect(p) })
			return
		}
		a.extraNode(m, p)
		m.Item(a.tr("编辑", "Edit")).OnClick(func() { a.editor(p) })
		m.Separator()
		m.Item(a.tr("断开档案全部连接", "Disconnect all profile sessions")).OnClick(func() { a.requestDisconnect(p) })
		m.Separator()
		m.Item(a.tr("删除", "Delete")).OnClick(func() { a.remove(p) })
	}).Children(func() {
		ui.Box().Style(s.Width(2), s.Height(16), s.NoShrink(true), s.MarginRight(depth*12), s.Background(func() s.Color {
			if a.activeRow.Get() == row {
				return accent
			}
			return s.Transparent
		}))
		if a.marked[p.ID] {
			icon("circle-check", 16)
		} else {
			icon("server", 16)
		}
		label := p.Name
		if a.query.Peek() != "" && p.Group != "" {
			label += " · " + p.Group
		}
		ui.Text(label).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		if p.Method() == "pending" {
			ui.Text(a.tr("待补充", "Setup needed")).Style(s.TextColor(muted), s.FontSize(12), s.NoShrink(true))
		}
		ui.Show(func() bool {
			a.revision.Get()
			a.treeRev.Get()
			for _, t := range a.tabs {
				if t.p.ID == p.ID && t.term != nil && !t.failed.Get() {
					return true
				}
			}
			return false
		}, func() {
			ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(controlRadius), s.Background(success))
		})
	})
}

func (a *app) menuTool(name, label string) ui.Element {
	return ui.Themed(a.menuTheme).Style(s.Background(s.Transparent), s.TextColor(fg), s.Width(28), s.Height(28), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(controlRadius), s.Hover(s.Background(selected))).Tooltip(label).Children(func() { icon(name, 16) })
}

func (a *app) tabButton(t *tab, position int, width func() float32, divider bool, click *ui.Signal[stripClick]) {
	islands := a.islands != nil && a.islands.Peek()
	active := func() bool { return a.current.Get() == t }
	row := ui.Row().Style(s.Width(width), s.Height(tabHeight), s.Align(s.Center), s.Overflow(s.Clip), s.NoShrink(true))
	if islands {
		row.Style(s.Height(28), s.Radius(6), s.Background(pair("#E4E8ED", "#2B3039")), s.Hover(s.Background(border)),
			s.When(active, s.Background(selected), s.Hover(s.Background(selected))))
	} else {
		row.Style(s.When(func() bool { return !active() }, s.Hover(s.Background(selected))),
			s.When(active, s.Background(s.Palette.Background), s.BorderWidth(2, 0, 0, 0), s.BorderColor(accent)))
	}
	hover := ui.NewSignal(false)
	held := ui.NewSignal(false)
	// MyGo sends pointer events to the captured child, without bubbling.
	middleDown := false
	middleClose := func(e ui.PointerEvent) {
		switch e.Kind {
		case ui.PointerPress:
			middleDown = e.Button == 2
		case ui.PointerCancel:
			middleDown = false
		case ui.PointerRelease:
			closeHere := middleDown && e.Button == 2 && row.Bounds().Contains(e.Window)
			middleDown = false
			if closeHere {
				a.closeTab(t)
			}
		}
	}
	a.sshDropTarget(row, t)
	a.stripDrop(row, t)
	row.OnHover(func(in bool) {
		hover.Set(in)
		if !in && click.Peek().target == t {
			click.Set(stripClick{})
		}
	}).OnPointerMove(func(x, y float32) {
		if c := click.Peek(); c.target == t {
			dx, dy := x-c.at.X, y-c.at.Y
			if dx*dx+dy*dy > stripClickSlop*stripClickSlop {
				click.Set(stripClick{})
			}
		}
	})
	row.OnPointer(middleClose).ContextMenu(func(m *ui.Menu) { a.tabMenu(m, t) }).Children(func() {
		title := func() string { a.revision.Get(); return a.stripTitle(t) }
		double := false
		var press ui.Point
		button := ui.Row().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip)).Tooltip(title).KeepFocus().Drag(t).OnPointer(middleClose).OnPointer(func(e ui.PointerEvent) {
			// A direct press can precede the first hover frame. Keep the
			// switch target stable until release or drag cancellation.
			if e.Kind == ui.PointerPress {
				r := row.Bounds()
				press = ui.Point{X: e.Window.X - r.X, Y: e.Window.Y - r.Y}
				double = e.Button == 0 && e.Clicks == 2
				held.Set(true)
			}
			if e.Kind == ui.PointerRelease || e.Kind == ui.PointerCancel {
				held.Set(false)
			}
		}).Focusable().OnKey(func(e ui.KeyEvent) bool {
			if e.Mods == 0 && (e.Key == ui.KeyEnter || e.Key == ui.KeySpace) {
				a.selectTab(t)
				return true
			}
			return false
		}).OnClick(func() {
			if double && t.group != nil {
				a.maximizePane(t)
			} else {
				if previous := a.current.Peek(); previous != t && row.Bounds().W < 96 {
					click.Set(stripClick{target: t, previous: previous, at: press})
				}
				a.selectTab(t)
			}
		}).Children(func() {
			ui.Show(func() bool { return width() >= 110 }, func() {
				symbol := "terminal"
				if t.files != nil {
					symbol = "folder-open"
				} else if t.mappingFilter != nil {
					symbol = "network"
				} else if t.globalQueue() {
					symbol = "arrow-up-down"
				}
				icon(symbol, 16).Style(s.MarginLeft(8))
			})
			ui.Show(func() bool { return width() < 70 }, func() {
				ui.Text(fmt.Sprint(position)).Style(s.NoWrap(true))
			}, func() {
				ui.Text(func() string { a.revision.Get(); return t.name() }).Style(s.PaddingLeft(5), s.SingleLine(true))
				if t.ordinal > 1 {
					ui.Text(fmt.Sprintf(" · %d", t.ordinal)).Style(s.NoShrink(true), s.NoWrap(true))
				}
				ui.Box().Style(s.Grow(1))
			})
		})
		// Keep the pointer target mounted when the launcher resolves its title.
		ui.Effect(func() { a.revision.Get(); button.Label(t.title()) })
		// Below 48 DIP the whole inactive tab remains a switch target.
		ui.Show(func() bool {
			if c := click.Get(); c.target == t && active() {
				// Don't introduce a close button under the first click.
				return width() >= 48 && c.at.X+stripClickSlop < width()-tabCloseSize
			}
			return active() || width() >= 96 || width() >= 48 && !held.Get() && (hover.Get() || row.FocusWithin())
		}, func() {
			// MyGo may synthesize a click on primary release after
			// another button captured the same control.
			blockClick := false
			closePointer := func(e ui.PointerEvent) {
				switch e.Kind {
				case ui.PointerPress:
					blockClick = e.Button != 0
				case ui.PointerCancel:
					blockClick = false
				case ui.PointerRelease:
					if blockClick && e.Button == 0 {
						a.c.Post(func() { blockClick = false })
					} else {
						blockClick = false
					}
				}
				middleClose(e)
			}
			ui.Box().Style(s.Width(tabCloseSize), s.Height(tabCloseSize), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(controlRadius), s.Hover(s.Background(selected))).Focusable().Label(a.tr("关闭标签", "Close tab")).OnPointer(closePointer).Tooltip(a.tr("关闭标签", "Close tab")).OnClick(func() {
				if !blockClick {
					a.closeTab(t)
				}
			}).OnKey(func(e ui.KeyEvent) bool {
				if e.Mods == 0 && (e.Key == ui.KeyEnter || e.Key == ui.KeySpace) {
					a.closeTab(t)
					return true
				}
				return false
			}).Children(func() { icon("x", 16) })
		})
		if !islands && divider {
			ui.Box().Hidden(active).Style(s.Width(1), s.Height(18), s.Background(border))
		}
	})
}

func (a *app) islandPage() bool {
	t := a.current.Get()
	return a.islands.Get() && t != nil && (t.files != nil || t.mappingFilter != nil)
}

func (a *app) workspace() {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(bg), s.When(a.islandPage, s.Background(bar)),
		s.When(a.islands.Get, s.Radius(islandRadius), s.Overflow(s.Clip))).Children(func() {
		ui.Row().Style(s.Height(tabHeight), s.NoShrink(true), s.Align(s.Center), s.Background(bar), s.When(a.islands.Get, s.Background(side)), s.When(a.islandPage, s.Radius(islandRadius), s.MarginBottom(islandGap)), s.Width(s.Fill), s.BorderColor(border)).Children(func() {
			a.tabStrip()
			ui.Box().Style(s.Width(1), s.Height(18), s.MarginX(6), s.Background(border), s.NoShrink(true))
			ui.Dynamic(func() {
				if t := a.current.Get(); t != nil {
					if t.failed.Get() {
						tool("refresh-cw", a.tr("重连", "Reconnect"), 16, func() { a.reopen(t, true) })
					} else {
						// Reserve Reconnect throughout a split, including before the first disconnect.
						ui.Show(func() bool {
							a.revision.Get()
							return slices.ContainsFunc(a.tabs, func(other *tab) bool { return other.group != nil })
						}, func() { ui.Box().Style(s.Width(28), s.NoShrink(true)) })
					}
					a.menuTool("ellipsis", a.tr("更多", "More")).Label(a.tr("更多", "More")).PopoverMenuButton(func(m *ui.Menu) { a.tabMenu(m, t) }, a.menuOptions())
				}
			})
			a.menuTool("plus", a.tr("新建", "New")).KeepFocus().Label(a.tr("新建", "New")).PopoverMenuButton(a.newMenu, a.menuOptions())
		})
		a.workspaceContent()
	})
}

// File and mapping pages own their scroll viewports. Only the standalone
// transfer page can grow taller than the workspace.
func (a *app) workspacePage(t *tab) {
	switch {
	case t.files != nil:
		t.view = a.fileView(t)
	case t.mappingFilter != nil:
		t.view = a.mappingPage(t)
	default:
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Scroll)).Children(func() {
			t.view = a.transfersView(t).Style(s.MinHeight(240))
		})
	}
}

func (a *app) welcome() {
	// Center within the scroll viewport itself. A nested growing column
	// would get unbounded height and size only to its contents.
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Scroll),
		s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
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
	ui.Row().Style(s.Height(statusHeight), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.PaddingX(10), s.Gap(10), s.FontSize(12), s.Background(bar)).Children(func() {
		ui.Text(func() string {
			t := a.current.Get()
			if t == nil {
				return "Hoptern"
			}
			if t.local != nil || t.mappingFilter != nil || t.globalQueue() {
				return t.state.Get()
			}
			return t.state.Get() + "   " + endpoint(t.p)
		}).Style(s.Grow(1), s.SingleLine(true))
		ui.Show(func() bool {
			a.revision.Get()
			t := a.current.Get()
			return t != nil && t.recording != nil && t.recording.Get()
		}, func() {
			ui.Text(a.tr("● 记录中 · 停止", "● Logging · Stop")).Style(s.TextColor(danger), s.Cursor(s.CursorPointer)).OnClick(func() { a.current.Peek().stopRecording() })
		})
		a.updateStatus()
		messageText(a.notice).Style(s.MaxWidth(s.Percent(55)), s.SingleLine(true)).OnClick(func() {
			a.notice.Set(message{})
		})
		ui.Text(func() string {
			a.treeRev.Get()
			t := a.current.Get()
			if t == nil || t.mappingFilter != nil || t.queueView != nil {
				return fmt.Sprintf("UI  %d%%", a.data.Settings.Zoom)
			}
			return fmt.Sprintf("UTF-8    %s    %d pt", t.size.Get(), t.points)
		})
	})
}

func (a *app) tabMenu(m *ui.Menu, t *tab) {
	a.moreTabs(m, t)
	if t.mappingFilter != nil || t.queueView != nil {
		if t.files != nil {
			m.Item(a.tr("断开主机", "Disconnect host")).OnClick(func() { a.disconnect(t.p.ID) })
		}
		m.Item(a.tr("关闭标签", "Close tab")).OnClick(func() { a.closeTab(t) })
		return
	}
	if t.local == nil {
		if _, ok := a.saved(t.p.ID); ok {
			m.Item(a.tr("打开文件管理", "Open file manager")).OnClick(func() { a.filesFromTerminal(t) })
		} else if t.temporary {
			m.Item(a.tr("文件管理 · 请先保存档案", "Files · save profile first")).OnClick(func() { a.saveTemporary(t) })
		}
	}
	a.paneMenu(m, t)
	a.recordingMenu(m, t)
	m.Item(a.tr("复制当前会话", "Duplicate session")).OnClick(func() { a.reopen(t, false) })
	if t.local == nil {
		if t.details != "" {
			m.Item(a.tr("连接详情", "Connection details")).OnClick(func() {
				a.show(&dialog{build: func() {
					ui.Text(endpoint(t.p) + " · " + t.p.Method())
					ui.Text(a.tr("实际协商", "Negotiated")+"\n"+t.details+"\n\n"+a.tr("配置偏好", "Preferences")+"\n"+preferenceText(t.actual)).Style(s.Overflow(s.Scroll), s.Shrink(1))
					ui.Button(a.tr("关闭", "Close")).OnClick(a.finish)
				}})
			})
		}
		if _, ok := a.saved(t.p.ID); !ok && t.temporary && t.p.CredentialRef == "" {
			m.Item(a.tr("另存为档案", "Save as profile")).OnClick(func() { a.saveTemporary(t) })
		}
		if !t.failed.Peek() {
			m.Item(a.tr("断开此终端连接", "Disconnect this terminal connection") + " · " + endpoint(t.p)).OnClick(func() { a.confirmDisconnect(t.p.ID, t) })
			if _, ok := a.saved(t.p.ID); ok {
				m.Item(a.tr("断开档案全部连接", "Disconnect all profile sessions")).OnClick(func() { a.disconnect(t.p.ID) })
			}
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
