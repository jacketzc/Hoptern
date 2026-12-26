package main

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
)

type pane = paneTree[*tab]

type paneGroup struct {
	root             *pane
	focus, maximized *tab
	number, color    int
	name             string
	folded           bool
}

func (a *app) groupTitle(g *paneGroup) string {
	if g.name != "" {
		return g.name
	}
	return fmt.Sprintf(a.tr("分屏 %d", "Split %d"), g.number)
}

func (t *tab) terminalTab() bool {
	return t != nil && t.files == nil && t.mappingFilter == nil && t.queueView == nil
}

func (a *app) liveTab(t *tab) bool {
	return t != nil && !a.closing && slices.Contains(a.tabs, t)
}

func (a *app) liveGroup(g *paneGroup) bool {
	return g != nil && a.liveTab(g.focus) && g.focus.group == g
}

func (a *app) members(g *paneGroup) []*tab {
	var out []*tab
	for _, t := range a.tabs {
		if t.group == g {
			out = append(out, t)
		}
	}
	return out
}

func (a *app) selectTab(t *tab) {
	if !a.liveTab(t) {
		return
	}
	if g := t.group; g != nil {
		g.focus = t
		if g.maximized != nil && g.maximized != t {
			// Selecting the hidden member already changes current, which
			// updates the visible tree without replacing its tab button.
			g.maximized = nil
		}
	}
	a.current.Set(t)
	if t.terminalTab() && t.view.Valid() {
		t.view.Focus()
	}
}

func (a *app) maximizePane(t *tab) {
	if !a.liveTab(t) || t.group == nil {
		return
	}
	g := t.group
	if g.maximized == t {
		g.maximized = nil
	} else {
		g.maximized = t
	}
	a.selectTab(t)
	bump(a.revision)
}

func (a *app) replacePane(old, t *tab) {
	if g := old.group; g != nil {
		g.root = g.root.replace(old, &pane{leaf: t})
		old.group, t.group = nil, g
		if g.focus == old {
			g.focus = t
		}
		if g.maximized == old {
			g.maximized = t
		}
	}
}

// Detach does not touch session resources. The caller owns tab order,
// disposal (if any) and publishing the revision.
func detachPane(t *tab) *tab {
	g := t.group
	if g == nil {
		return nil
	}
	next, _ := g.root.neighbor(t)
	g.root = g.root.replace(t, nil)
	t.group = nil
	if g.focus == t {
		g.focus = next
	}
	if g.maximized == t {
		g.maximized = nil
	}
	if g.root.first == nil {
		g.root.leaf.group = nil
	}
	return next
}

func (a *app) splitCandidate(target, from *tab, edge paneEdge) *pane {
	if edge == noEdge || !target.terminalTab() || !a.liveTab(target) || from == target {
		return nil
	}
	root := &pane{leaf: target}
	if target.group != nil {
		root = target.group.root
	}
	if from != nil {
		if !from.terminalTab() || !a.liveTab(from) {
			return nil
		}
		if target.group != nil && from.group == target.group {
			root = root.replace(from, nil)
		}
	}
	candidate := root.split(target, from, edge)
	box := a.canvas.LayoutBounds()
	gap := float32(1)
	if a.islands.Peek() {
		gap = islandGap
	}
	if !candidate.fits(box.W, box.H, gap) {
		return nil
	}
	return candidate
}

func (a *app) splitTooSmall() {
	a.notice.Set(failure(a.tr("空间不足，每格至少需要 240 × 120 DIP", "Each pane needs at least 240 × 120 DIP")))
}

func (a *app) joinPane(target, from *tab, edge paneEdge) {
	root := a.splitCandidate(target, from, edge)
	if root == nil || from == nil {
		a.splitTooSmall()
		return
	}
	g := target.group
	if g == nil || from.group != g {
		detachPane(from)
		if g == nil {
			n := 1
			for _, t := range a.tabs {
				if t.group != nil {
					n = max(n, t.group.number+1)
				}
			}
			g = &paneGroup{number: n, color: (n - 1) % len(groupColors)}
			target.group = g
		}
		i := slices.Index(a.tabs, from)
		a.tabs = slices.Delete(a.tabs, i, i+1)
		at := slices.Index(a.tabs, target)
		if edge == paneRight || edge == paneBottom {
			at++
		}
		a.tabs = slices.Insert(a.tabs, at, from)
		from.group = g
	}
	g.root, g.maximized, g.folded = root, nil, false
	a.selectTab(from)
	bump(a.revision)
}

func (a *app) releasePane(t *tab) {
	if !a.liveTab(t) || t.group == nil {
		return
	}
	g := t.group
	detachPane(t)
	if rest := a.members(g); len(rest) != 0 {
		i := slices.Index(a.tabs, t)
		a.tabs = slices.Delete(a.tabs, i, i+1)
		at := slices.Index(a.tabs, rest[len(rest)-1]) + 1
		a.tabs = slices.Insert(a.tabs, at, t)
	}
	a.selectTab(t)
	bump(a.revision)
}

func (a *app) ungroup(g *paneGroup) {
	if !a.liveGroup(g) {
		return
	}
	for _, t := range a.members(g) {
		t.group = nil
	}
	bump(a.revision)
}

func (a *app) closeGroup(g *paneGroup) {
	if !a.liveGroup(g) {
		return
	}
	list := a.members(g)
	msg := fmt.Sprintf(a.tr("关闭「%s」中的 %d 个终端并结束对应 Shell？", "Close “%s” and stop all %d terminal sessions?"), a.groupTitle(g), len(list))
	a.ask(msg, a.tr("关闭分屏组", "Close split group"), func() {
		if !slices.Equal(list, a.members(g)) {
			a.closeGroup(g)
			return
		}
		for _, t := range list {
			a.closeTab(t)
		}
	}, nil)
}

// The strip is a list of contiguous groups and standalone tabs. Dragging
// between blocks moves the entire block. Only pane drops edit the tree.
func (a *app) reorderTabs(from, to *tab, whole bool) {
	if !a.liveTab(from) || !a.liveTab(to) || from == to {
		return
	}
	if from.group == to.group {
		if !whole && moveTab(a.tabs, from, to) {
			bump(a.revision)
		}
		return
	}
	block := func(t *tab) (int, int) {
		i := slices.Index(a.tabs, t)
		j := i + 1
		if g := t.group; g != nil {
			for i > 0 && a.tabs[i-1].group == g {
				i--
			}
			for j < len(a.tabs) && a.tabs[j].group == g {
				j++
			}
		}
		return i, j
	}
	i, j := block(from)
	left, right := block(to)
	moveStripBlock(a.tabs, i, j, left, right)
	bump(a.revision)
}

func (a *app) stripDrop(el ui.Element, target *tab) {
	el.OnDrop(func(from *tab, _ ui.Point) { a.reorderTabs(from, target, false) }).
		OnDrop(func(g *paneGroup, _ ui.Point) { a.reorderTabs(g.focus, target, true) })
}
