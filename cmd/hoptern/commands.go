package main

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func (a *app) menus() {
	ui.Row().Style(s.Height(28), s.Align(s.Center), s.Width(s.Fill), s.Background(side), s.PaddingX(4)).Children(func() {
		menu := func(name string, build func(*ui.Menu)) {
			ui.Text(name).Style(s.Padding(4, 9), s.Radius(4), s.Hover(s.Background(selected))).PopoverMenuButton(build)
		}
		menu(a.tr("文件", "File"), func(m *ui.Menu) {
			m.Item(a.tr("新建连接", "New connection")).OnClick(func() { a.editor(profile.Profile{}) })
			if t := a.current.Peek(); t != nil {
				m.Item(a.tr("新终端", "New terminal")).OnClick(func() { a.open(t.p, nil) })
				m.Item(a.tr("关闭标签", "Close tab")).OnClick(func() { a.closeTab(t) })
			}
			m.Item(a.tr("退出", "Quit")).OnClick(a.w.Close)
		})
		menu(a.tr("编辑", "Edit"), func(m *ui.Menu) {
			m.Item(a.tr("查找连接", "Find connection")).OnClick(a.find)
			for _, p := range a.data.Profiles {
				if p.ID == a.selected.Peek() {
					m.Item(a.tr("编辑连接", "Edit profile")).OnClick(func() { a.editor(p) })
					m.Item(a.tr("删除连接", "Delete profile")).OnClick(func() { a.remove(p) })
				}
			}
		})
		menu(a.tr("视图", "View"), func(m *ui.Menu) {
			m.Item(a.tr("切换侧栏", "Toggle sidebar")).OnClick(func() { a.sidebar.Set(!a.sidebar.Peek()) })
			m.Item(a.tr("放大界面", "Zoom in")).OnClick(func() { a.zoom(1) })
			m.Item(a.tr("缩小界面", "Zoom out")).OnClick(func() { a.zoom(-1) })
			m.Item(a.tr("恢复 100%", "Reset zoom")).OnClick(func() { a.zoom(0) })
		})
		menu(a.tr("工具", "Tools"), func(m *ui.Menu) { m.Item(a.tr("设置", "Settings")).OnClick(a.settings) })
		menu(a.tr("帮助", "Help"), func(m *ui.Menu) {
			m.Item(a.tr("关于 Hoptern", "About Hoptern")).OnClick(func() {
				a.show(&dialog{build: func() {
					icon("hoptern", 40)
					ui.Text("Hoptern   v0.1.0 M1\nLightweight SSH Workspace")
					ui.Text(a.tr("新建连接  Ctrl+Shift+N    切换标签  Ctrl+Tab\n复制 / 粘贴  Ctrl+Shift+C / V", "New connection  Ctrl+Shift+N    Switch tab  Ctrl+Tab\nCopy / paste  Ctrl+Shift+C / V"))
					ui.Button(a.tr("关闭", "Close")).OnClick(a.finish)
				}})
			})
		})
		ui.Box().Style(s.Grow(1))
		labels := a.themeLabels()
		ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Padding(3, 8), s.Radius(4), s.Hover(s.Background(selected))).PopoverMenuButton(func(m *ui.Menu) {
			for i, label := range labels {
				m.Item(label).Radio(i == a.themeIndex()).OnClick(func() {
					a.data.Settings.Theme = themeModes[i]
					a.applyTheme(themeModes[i])
					a.save()
				})
			}
		}).Children(func() {
			ui.Text(func() string { a.treeRev.Get(); return a.tr("主题 · ", "Theme · ") + labels[a.themeIndex()] })
			icon("chevron-down", 16)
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
	if a.modal.Peek() || a.closing {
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
		case ui.KeyT:
			if t != nil {
				a.open(t.p, nil)
			} else {
				a.editor(profile.Profile{})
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
