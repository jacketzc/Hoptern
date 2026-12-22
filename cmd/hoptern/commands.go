package main

import (
	"slices"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern"
	"github.com/jacketzc/Hoptern/assets"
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

// Drawn menu buttons use non-modal layers. Suspend workspace shortcuts
// until the menu closes, including when its trigger is unmounted.
func (a *app) menuOptions() ui.PopoverMenuButtonOptions {
	open := ui.NewSignal(false)
	ui.Effect(func() {
		if open.Get() {
			a.openMenus++
			ui.OnCleanup(func() { a.openMenus-- })
		}
	})
	return ui.PopoverMenuButtonOptions{Open: open}
}

func (a *app) menus() {
	ui.Themed(a.menuTheme).Style(s.Direction(s.Horizontal), s.FontSize(13), s.TextColor(fg), s.Height(28), s.Align(s.Center), s.Width(s.Fill), s.Background(side), s.PaddingX(4)).Children(func() {
		menu := func(name string, build func(*ui.Menu)) {
			ui.Text(name).Style(s.Padding(4, 9), s.Radius(4), s.Hover(s.Background(selected))).PopoverMenuButton(build, a.menuOptions())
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
					ui.Text("Hoptern   v" + hoptern.Version() + "\nLightweight SSH Workspace")
					ui.Text(a.tr("复制 / 粘贴", "Copy / paste") + "  Ctrl+Shift+C / V")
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

func menuIcon(name string) *mygo.MenuIcon {
	b, _ := assets.Files.ReadFile("icons/" + name + ".svg")
	ic, _ := mygo.NewMenuIconSVG(ui.MustParseSVG(b), true)
	return ic
}

func (a *app) newMenu(m *ui.Menu) {
	m.Item(a.tr("新建连接", "New connection") + "    " + a.keyText("new")).Icon(menuIcon("server")).OnClick(func() { a.editor(profile.Profile{}) })
	m.Item(a.tr("快速连接", "Quick connect") + "    " + a.keyText("quick")).Icon(menuIcon("arrow-right")).OnClick(a.quickDialog)
	m.Item(a.tr("本地终端", "Local terminal") + "    " + a.keyText("local")).Icon(menuIcon("terminal")).OnClick(a.localTerminal)
	m.Separator()
	t := a.current.Peek()
	m.Item(a.tr("复制当前会话", "Duplicate session") + "    " + a.keyText("duplicate")).Icon(menuIcon("copy")).Disabled(t == nil || t.mappingFilter != nil || t.queueView != nil).OnClick(func() {
		if t != nil {
			a.reopen(t, false)
		}
	})
}
