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
		{"splitRight", "向右新建分屏", "New split to the right", right},
		{"splitDown", "向下新建分屏", "New split below", down},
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
	if !t.terminalTab() || !a.liveTab(t) || t.group != nil {
		return nil
	}
	var out []*tab
	for _, candidate := range a.tabs {
		if candidate != t && candidate.terminalTab() && candidate.group == nil {
			out = append(out, candidate)
		}
	}
	return out
}

func (a *app) splitWith(edge paneEdge) string {
	if edge == paneRight {
		return a.tr("向右分屏，选择已有终端", "Split right with existing terminal")
	}
	return a.tr("向下分屏，选择已有终端", "Split down with existing terminal")
}

type paneAction struct {
	label   string
	run     func()
	choices []paneAction
}

// Tab titles, More and the native terminal popup share these actions.
// A menu can outlive a move or reconnect. Keep its original target, and
// reserve cross-group moves for explicit drops.
func (a *app) paneActions(t *tab) []paneAction {
	if !t.terminalTab() || !a.liveTab(t) {
		return nil
	}
	g := t.group
	var actions []paneAction
	add := func(label string, run func()) {
		actions = append(actions, paneAction{label: label, run: func() {
			if a.liveTab(t) && t.group == g {
				run()
			}
		}})
	}
	for _, id := range []string{"splitRight", "splitDown"} {
		add(a.paneLabel(id, t), func() { a.runPaneCommand(id, t) })
	}
	if g != nil {
		maximized := g.maximized
		add(a.paneLabel("maximizePane", t), func() {
			if g.maximized == maximized {
				a.maximizePane(t)
			}
		})
		add(a.tr("移出分屏组", "Remove from split group"), func() { a.releasePane(t) })
	} else if candidates := a.otherTerminals(t); len(candidates) > 0 {
		for _, edge := range []paneEdge{paneRight, paneBottom} {
			sub := paneAction{label: a.splitWith(edge)}
			for _, source := range candidates {
				sub.choices = append(sub.choices, paneAction{label: a.stripTitle(source), run: func() {
					if slices.Contains(a.otherTerminals(t), source) {
						a.joinPane(t, source, edge)
					}
				}})
			}
			actions = append(actions, sub)
		}
	}
	return actions
}

func (a *app) paneMenu(m *ui.Menu, t *tab) {
	a.paneMenuItems(m, t)
	m.Separator()
}

func (a *app) paneMenuItems(m *ui.Menu, t *tab) {
	for _, action := range a.paneActions(t) {
		if action.run != nil {
			m.Item(action.label).OnClick(action.run)
			continue
		}
		m.Submenu(action.label, func(m *ui.Menu) {
			for _, choice := range action.choices {
				m.Item(choice.label).OnClick(choice.run)
			}
		})
	}
}

func (a *app) groupMenu(m *ui.Menu, g *paneGroup) {
	if !a.liveGroup(g) {
		return
	}
	m.Item(a.tr("重命名分屏组", "Rename split group")).OnClick(func() {
		if !a.liveGroup(g) {
			return
		}
		name := ui.NewSignal(g.name)
		a.show(&dialog{build: func() {
			field(a.tr("组名", "Group name"), name).Focus()
			a.actions(func() {
				ui.PrimaryButton(a.tr("应用", "Apply")).OnClick(func() {
					a.finish()
					if a.liveGroup(g) {
						g.name = strings.TrimSpace(name.Peek())
						bump(a.revision)
					}
				})
			})
		}})
	})
	m.Submenu(a.tr("分屏组颜色", "Group color"), func(m *ui.Menu) {
		for i, c := range groupColors {
			m.Item(a.tr(c.zh, c.en)).Radio(i == g.color).OnClick(func() {
				if a.liveGroup(g) {
					g.color = i
					bump(a.revision)
				}
			})
		}
	})
	m.Separator()
	m.Item(a.paneLabel("ungroup", g.focus)).OnClick(func() { a.ungroup(g) })
	m.Item(a.paneLabel("closeGroup", g.focus)).OnClick(func() { a.closeGroup(g) })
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
	actions := a.paneActions(t)
	if len(actions) == 0 {
		return
	}
	menu.Append(mygo.Separator())
	for _, action := range actions {
		if action.run != nil {
			menu.Append(item(action.label, action.run))
			continue
		}
		sub := &mygo.MenuItem{Label: action.label}
		for _, choice := range action.choices {
			sub.Submenu = append(sub.Submenu, item(choice.label, choice.run))
		}
		menu.Append(sub)
	}
}
