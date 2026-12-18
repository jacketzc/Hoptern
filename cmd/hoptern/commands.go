package main

import (
	"slices"

	"github.com/egoist/mygo"
	"github.com/jacketzc/Hoptern/assets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// Drawn menus inherit the trigger's palette, including keyboard highlights.
func (a *app) menuTheme() *ui.Theme {
	base := a.theme.Get()
	if base == nil {
		base = a.c.Theme()
	}
	theme := *base
	theme.Accent, theme.AccentText = selected, fg
	return &theme
}

func (a *app) menus() {
	ui.Themed(a.menuTheme).Style(s.Direction(s.Horizontal), s.FontSize(13), s.TextColor(fg), s.Height(28), s.Align(s.Center), s.Width(s.Fill), s.Background(side), s.PaddingX(4)).Children(func() {
		menu := func(name string, build func(*ui.Menu)) {
			ui.Text(name).Style(s.Padding(4, 9), s.Radius(4), s.Hover(s.Background(selected))).PopoverMenuButton(build)
		}
		menu(a.tr("文件", "File"), func(m *ui.Menu) {
			a.newMenu(m)
			m.Separator()
			if t := a.current.Peek(); t != nil {
				m.Item(a.tr("关闭标签", "Close tab")).OnClick(func() { a.closeTab(t) })
			}
			m.Item(a.tr("退出", "Quit")).OnClick(a.w.Close)
		})
		menu(a.tr("编辑", "Edit"), func(m *ui.Menu) {
			m.Item(a.tr("查找连接", "Find connection")).OnClick(a.find)
			for _, p := range a.data.Profiles {
				if p.ID == a.selected.Peek() {
					m.Item(a.tr("编辑连接", "Edit profile") + " · " + p.Name).OnClick(func() { a.editor(p) })
					m.Separator()
					m.Item(a.tr("删除连接", "Delete profile") + " · " + p.Name).OnClick(func() { a.remove(p) })
				}
			}
		})
		menu(a.tr("视图", "View"), func(m *ui.Menu) {
			m.Item(a.tr("切换侧栏", "Toggle sidebar")).OnClick(func() { a.sidebar.Set(!a.sidebar.Peek()) })
			m.Item(a.tr("放大界面", "Zoom in")).OnClick(func() { a.zoom(1) })
			m.Item(a.tr("缩小界面", "Zoom out")).OnClick(func() { a.zoom(-1) })
			m.Item(a.tr("恢复 100%", "Reset zoom")).OnClick(func() { a.zoom(0) })
			m.Separator()
			m.Submenu(a.tr("主题", "Theme"), func(m *ui.Menu) {
				for i, label := range a.themeLabels() {
					m.Item(label).Radio(i == a.themeIndex()).OnClick(func() {
						a.data.Settings.Theme = themeModes[i]
						a.applyTheme(themeModes[i])
						a.save()
					})
				}
			})
		})
		menu(a.tr("工具", "Tools"), func(m *ui.Menu) { m.Item(a.tr("设置", "Settings")).OnClick(a.settings) })
		menu(a.tr("帮助", "Help"), func(m *ui.Menu) {
			m.Item(a.tr("关于 Hoptern", "About Hoptern")).OnClick(func() {
				a.show(&dialog{build: func() {
					icon("hoptern", 40)
					ui.Text("Hoptern   v0.1.0 M2\nLightweight SSH Workspace")
					ui.Text(a.tr("新建连接  Ctrl+Shift+N    切换标签  Ctrl+Tab\n复制 / 粘贴  Ctrl+Shift+C / V", "New connection  Ctrl+Shift+N    Switch tab  Ctrl+Tab\nCopy / paste  Ctrl+Shift+C / V"))
					ui.Button(a.tr("关闭", "Close")).OnClick(a.finish)
				}})
			})
		})
	})
}

func (a *app) find() {
	a.sidebar.Set(true)
	a.post(func() {
		if a.sidebar.Peek() {
			a.search.Focus()
		}
	})
}

var zoomLevels = []int{75, 90, 100, 110, 125, 150, 175, 200}

func (a *app) zoom(step int) {
	i, _ := slices.BinarySearch(zoomLevels, a.data.Settings.Zoom)
	if step == 0 {
		i = 2
	} else {
		i = max(0, min(len(zoomLevels)-1, i+step))
	}
	a.data.Settings.Zoom = zoomLevels[i]
	a.preferences()
	a.save()
}

func (a *app) shortcut(mods ui.Modifiers, k ui.Key) bool {
	if a.modal.Peek() || a.closing || a.sidebar.Peek() && a.search.FocusWithin() {
		return false
	}
	t := a.current.Peek()
	switch mods {
	case ui.Ctrl:
		switch k {
		case ui.KeyTab:
			if len(a.tabs) > 0 {
				a.current.Set(a.tabs[(slices.Index(a.tabs, t)+1)%len(a.tabs)])
			}
		case ui.KeyK:
			a.find()
		case ui.KeyEqual:
			a.zoom(1)
		case ui.KeyMinus:
			a.zoom(-1)
		case ui.Key0:
			a.zoom(0)
		default:
			return false
		}
	case ui.Ctrl | ui.Shift:
		switch k {
		case ui.KeyN:
			a.editor(profile.Profile{})
		case ui.KeyQ:
			a.quickDialog()
		case ui.KeyL:
			a.localTerminal()
		case ui.KeyT:
			if t != nil {
				a.reopen(t, false)
			}
		case ui.KeyW:
			if t != nil {
				a.closeTab(t)
			}
		case ui.KeyEqual:
			a.zoom(1)
		default:
			return false
		}
	default:
		return false
	}
	return true
}

func menuIcon(name string) *mygo.MenuIcon {
	b, _ := assets.Files.ReadFile("icons/" + name + ".svg")
	ic, _ := mygo.NewMenuIconSVG(ui.MustParseSVG(b), true)
	return ic
}

func (a *app) newMenu(m *ui.Menu) {
	m.Item(a.tr("新建连接", "New connection") + "    Ctrl+Shift+N").Icon(menuIcon("server")).OnClick(func() { a.editor(profile.Profile{}) })
	m.Item(a.tr("快速连接", "Quick connect") + "    Ctrl+Shift+Q").Icon(menuIcon("arrow-right")).OnClick(a.quickDialog)
	m.Item(a.tr("本地终端", "Local terminal") + "    Ctrl+Shift+L").Icon(menuIcon("terminal")).OnClick(a.localTerminal)
	m.Separator()
	t := a.current.Peek()
	m.Item(a.tr("复制当前会话", "Duplicate session") + "    Ctrl+Shift+T").Icon(menuIcon("copy")).Disabled(t == nil).OnClick(func() {
		if t != nil {
			a.reopen(t, false)
		}
	})
}
