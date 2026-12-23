package main

import (
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// A group's check state is derived from all its children, including hidden
// rows. Empty groups are selectable leaves in their own right.
type exportNode struct {
	id, group, label, search string
	state                    *ui.Signal[ui.CheckState]
	children                 []*exportNode
}

func exportTree(d profile.Data, ids map[string]bool, group string) *exportNode {
	root := &exportNode{state: ui.NewSignal(ui.CheckOff)}
	byPath := map[string]*exportNode{"": root}
	for _, g := range d.Groups {
		byPath[g.Path] = &exportNode{group: g.Path, label: path.Base(g.Path), search: strings.ToLower(g.Path), state: ui.NewSignal(ui.CheckOff)}
	}
	add := func(parent string, n *exportNode) {
		p := byPath[parent]
		if p == nil {
			p = root
		}
		p.children = append(p.children, n)
	}
	for _, g := range d.Groups {
		add(g.Path[:max(0, strings.LastIndexByte(g.Path, '/'))], byPath[g.Path])
	}
	for _, p := range d.Profiles {
		label := p.Name + " · " + endpoint(p)
		n := &exportNode{id: p.ID, group: p.Group, label: label, search: strings.ToLower(label + " " + p.Group), state: ui.NewSignal(ui.CheckOff)}
		if ids[p.ID] {
			n.state.Set(ui.CheckOn)
		}
		add(p.Group, n)
	}
	if group != "" {
		if n := byPath[group]; n != nil {
			n.selectMatching("", ui.CheckOn)
		}
	} else if ids == nil {
		root.selectMatching("", ui.CheckOn)
	}
	return root
}

func (n *exportNode) selectMatching(query string, value ui.CheckState) {
	if len(n.children) == 0 && strings.Contains(n.search, query) {
		n.state.Set(value)
	}
	for _, child := range n.children {
		child.selectMatching(query, value)
	}
}

// Hidden unchecked leaves can keep the group mixed even when all visible
// leaves are checked. In that case a second click clears the visible set.
func (n *exportNode) uncheckedMatch(query string) bool {
	if len(n.children) == 0 {
		return n.state.Peek() == ui.CheckOff && strings.Contains(n.search, query)
	}
	for _, child := range n.children {
		if child.uncheckedMatch(query) {
			return true
		}
	}
	return false
}

func (n *exportNode) toggleGroup(query string) {
	if len(n.children) == 0 {
		return
	} // The checkbox has already changed the leaf.
	value := ui.CheckOff
	if n.uncheckedMatch(query) {
		value = ui.CheckOn
	}
	n.selectMatching(query, value)
}

func (n *exportNode) selection(ids, groups map[string]bool) ui.CheckState {
	state := n.state.Peek()
	for i, child := range n.children {
		v := child.selection(ids, groups)
		if i == 0 {
			state = v
		} else if v != state {
			state = ui.CheckMixed
		}
	}
	n.state.Set(state)
	if state == ui.CheckOn {
		if n.id != "" {
			ids[n.id] = true
		} else if n.group != "" {
			groups[n.group] = true
		}
	}
	return state
}

func (n *exportNode) matches(query string) bool {
	if strings.Contains(n.search, query) {
		return true
	}
	for _, child := range n.children {
		if child.matches(query) {
			return true
		}
	}
	return false
}

func exportStem(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("<>:\"/\\|?*", r) || unicode.Is(unicode.Bidi_Control, r) {
			return '_'
		}
		return r
	}, name)
	for i := range name {
		if i >= 180 {
			name = name[:i]
			break
		}
	}
	name = strings.Trim(name, " .")
	base, _, _ := strings.Cut(strings.ToUpper(name), ".")
	base = strings.TrimSpace(base)
	switch base {
	case "CON", "AUX", "NUL", "PRN", "CONIN$", "CONOUT$":
		return "_" + name
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if suffix, ok := strings.CutPrefix(base, prefix); ok && len([]rune(suffix)) == 1 && strings.Contains("0123456789¹²³", suffix) {
			return "_" + name
		}
	}
	return name
}

func exportFilename(d profile.Data, ids, groups map[string]bool, initialGroup string, full, encrypted bool, now time.Time) string {
	ext := ".json"
	if encrypted {
		ext = ".hoptern"
	}
	// Prefer the clicked group even if it contains a single connection.
	wholeGroup := func(group string) bool {
		if group == "" || !groups[group] {
			return false
		}
		for _, p := range d.Profiles {
			if ids[p.ID] != inGroup(p.Group, group) {
				return false
			}
		}
		for _, g := range d.Groups {
			if inGroup(g.Path, group) && !groups[g.Path] || groups[g.Path] && !inGroup(g.Path, group) && !inGroup(group, g.Path) {
				return false
			}
		}
		return true
	}
	if full || len(ids) == 0 && len(groups) == 0 {
		return now.Format("Hoptern-Backup-20060102") + ext
	}
	name := ""
	if wholeGroup(initialGroup) {
		name = path.Base(initialGroup)
	} else if len(ids) == 1 {
		for id := range ids {
			p, _ := d.Find(id)
			name = p.Name
			for g := range groups {
				if !inGroup(p.Group, g) {
					name = ""
					break
				}
			}
		}
	} else if len(groups) > 0 {
		top := ""
		for g := range groups {
			if top == "" || len(g) < len(top) {
				top = g
			}
		}
		if wholeGroup(top) {
			name = path.Base(top)
		}
	}
	if stem := exportStem(name); stem != "" {
		return stem + ext
	}
	return now.Format("Hoptern-Connections-20060102") + ext
}
