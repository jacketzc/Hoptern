package main

import (
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func paneDefaults(os string) []command {
	right, down := "", ""
	if os == "windows" {
		right, down = "Ctrl+Alt+Right", "Ctrl+Alt+Down"
	}
	return []command{
		{"splitRight", "向右拆分", "Split right", right},
		{"splitDown", "向下拆分", "Split down", down},
		{"maximizePane", "最大化或还原窗格", "Maximize or restore pane", "Ctrl+Shift+Enter"},
		{"ungroup", "解散分屏组", "Ungroup terminals", ""},
		{"closeGroup", "关闭分屏组", "Close split group", ""},
	}
}

var paneCommands = paneDefaults(runtime.GOOS)

func paneCommand(id string) bool {
	return slices.ContainsFunc(paneCommands, func(c command) bool { return c.id == id })
}

// An explicit empty binding disables a default. Upgrades must leave any
// custom binding in charge of a chord newly used by a pane command.
func paneBinding(keys map[string]string, cmd command) ui.KeyShortcut {
	raw, ok := keys[cmd.id]
	if ok {
		key, _ := ui.ParseKeyShortcut(raw)
		return key
	}
	key, _ := ui.ParseKeyShortcut(cmd.key)
	if !key.IsZero() {
		for _, other := range keys {
			if k, err := ui.ParseKeyShortcut(other); err == nil && k == key {
				return ui.KeyShortcut{}
			}
		}
	}
	return key
}

func (a *app) runPaneCommand(id string, t *tab) bool {
	if !t.terminalTab() || !a.liveTab(t) {
		return false
	}
	switch id {
	case "splitRight":
		a.reopenAt(t, false, paneRight)
	case "splitDown":
		a.reopenAt(t, false, paneBottom)
	case "maximizePane":
		a.maximizePane(t)
	case "ungroup":
		a.ungroup(t.group)
	case "closeGroup":
		a.closeGroup(t.group)
	default:
		return false
	}
	return true
}

func (a *app) paneLabel(id string, t *tab) string {
	for _, cmd := range paneCommands {
		if cmd.id != id {
			continue
		}
		label := a.tr(cmd.zh, cmd.en)
		if id == "maximizePane" {
			label = a.tr("最大化窗格", "Maximize pane")
			if t.group != nil && t.group.maximized == t {
				label = a.tr("还原窗格", "Restore pane")
			}
		}
		if key := a.keyText(id); key != "" {
			label += "    " + key
		}
		return label
	}
	return ""
}

func (a *app) otherTerminals(t *tab) []*tab {
	var out []*tab
	for _, candidate := range a.tabs {
		if candidate != t && candidate.terminalTab() {
			out = append(out, candidate)
		}
	}
	return out
}

func (a *app) splitWith(edge paneEdge) string {
	if edge == paneRight {
		return a.tr("向右拆分，选择已有终端", "Split right with existing terminal")
	}
	return a.tr("向下拆分，选择已有终端", "Split down with existing terminal")
}

func (a *app) choosePane(m *ui.Menu, t *tab, edge paneEdge) {
	for _, source := range a.otherTerminals(t) {
		m.Item(a.stripTitle(source)).OnClick(func() { a.joinPane(t, source, edge) })
	}
}

func (a *app) paneMenu(m *ui.Menu, t *tab) {
	for _, id := range []string{"splitRight", "splitDown"} {
		m.Item(a.paneLabel(id, t)).OnClick(func() { a.runPaneCommand(id, t) })
	}
	if len(a.otherTerminals(t)) > 0 {
		for _, edge := range []paneEdge{paneRight, paneBottom} {
			m.Submenu(a.splitWith(edge), func(m *ui.Menu) { a.choosePane(m, t, edge) })
		}
	}
	if g := t.group; g != nil {
		m.Item(a.paneLabel("maximizePane", t)).OnClick(func() { a.maximizePane(t) })
		m.Item(a.tr("移出分屏组", "Remove from split group")).OnClick(func() { a.releasePane(t) })
		m.Submenu(a.groupTitle(g), func(m *ui.Menu) { a.groupMenu(m, g) })
	}
	m.Separator()
}

func (a *app) groupMenu(m *ui.Menu, g *paneGroup) {
	t := g.focus
	m.Item(a.tr("重命名分屏组", "Rename split group")).OnClick(func() {
		name := ui.NewSignal(a.groupTitle(g))
		a.show(&dialog{build: func() {
			field(a.tr("组名", "Group name"), name).Focus()
			a.actions(func() {
				ui.PrimaryButton(a.tr("应用", "Apply")).OnClick(func() {
					a.finish()
					g.name = strings.TrimSpace(name.Peek())
					bump(a.revision)
				})
			})
		}})
	})
	m.Submenu(a.tr("分屏组颜色", "Group color"), func(m *ui.Menu) {
		for i, c := range groupColors {
			m.Item(a.tr(c.zh, c.en)).Radio(i == g.color).OnClick(func() { g.color = i; bump(a.revision) })
		}
	})
	for _, edge := range []paneEdge{paneRight, paneBottom} {
		m.Submenu(a.splitWith(edge), func(m *ui.Menu) { a.choosePane(m, t, edge) })
	}
	m.Separator()
	m.Item(a.paneLabel("ungroup", t)).OnClick(func() { a.ungroup(g) })
	m.Item(a.paneLabel("closeGroup", t)).OnClick(func() { a.closeGroup(g) })
}

// The terminal's native menu needs edit roles. Build its pane entries on
// demand so moving or renaming tabs cannot leave stale destinations.
func (a *app) nativePaneMenu(menu *mygo.Menu, t *tab) {
	item := func(label string, run func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) {
			a.post(func() {
				if a.current.Peek() == t && !a.modal.Peek() {
					run()
				}
			})
		}}
	}
	menu.Append(mygo.Separator())
	for _, id := range []string{"splitRight", "splitDown", "maximizePane"} {
		if id == "maximizePane" && t.group == nil {
			continue
		}
		menu.Append(item(a.paneLabel(id, t), func() { a.runPaneCommand(id, t) }))
	}
	for _, edge := range []paneEdge{paneRight, paneBottom} {
		sub := &mygo.MenuItem{Label: a.splitWith(edge)}
		for _, source := range a.otherTerminals(t) {
			sub.Submenu = append(sub.Submenu, item(a.stripTitle(source), func() { a.joinPane(t, source, edge) }))
		}
		if len(sub.Submenu) > 0 {
			menu.Append(sub)
		}
	}
}
