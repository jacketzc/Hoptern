package main

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stripItem struct {
	t        *tab
	position int
	header   *paneGroup
}

// While the pointer rests on a newly selected title, keep the old width
// allocation. Otherwise a second press can land on a different control.
type stripClick struct {
	target, previous *tab
	at               ui.Point
}

const (
	stripClickSlop = 4 // DIP of pointer motion between presses
	tabCloseSize   = 24
)

func (item stripItem) active(t *tab) bool {
	if item.header != nil {
		return item.header.folded && t != nil && t.group == item.header
	}
	return item.t == t
}

func (a *app) stripTitle(t *tab) string {
	if t.group == nil {
		return t.description()
	}
	return a.groupTitle(t.group) + " · " + t.description()
}

func (a *app) tabStrip() {
	strip := ui.Row().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.Height(s.Fill), s.Align(s.Center))
	size := strip.Size()
	// Preserve the title nodes and the pending click when a background
	// shell attaches. Only changes to the strip itself require new nodes.
	type entry struct {
		tab              *tab
		group            *paneGroup
		title, groupName string
		folded           bool
		color            int
	}
	structure := ui.NewMemoFunc(func() []entry {
		a.revision.Get()
		keys := make([]entry, len(a.tabs))
		for i, t := range a.tabs {
			keys[i] = entry{tab: t, group: t.group, title: t.title()}
			if g := t.group; g != nil {
				keys[i].groupName, keys[i].folded, keys[i].color = g.name, g.folded, g.color
			}
		}
		return keys
	}, slices.Equal[[]entry])
	strip.Children(func() {
		ui.Dynamic(func() {
			structure.Get()
			islands := a.islands != nil && a.islands.Get()
			items := make([]stripItem, 0, len(a.tabs))
			headers := make([]bool, 0, len(a.tabs))
			grouped := false
			for i, t := range a.tabs {
				if g := t.group; g != nil {
					grouped = true
					if i == 0 || a.tabs[i-1].group != g {
						items = append(items, stripItem{header: g})
						headers = append(headers, true)
					}
					if g.folded {
						continue
					}
				}
				items = append(items, stripItem{t: t, position: i + 1})
				headers = append(headers, false)
			}
			gap := float32(0)
			if islands {
				gap = stripGap
			}
			overflow := func() bool {
				return grouped || len(items) > 1 && size.Get().Width < float32(len(items))*76+gap*float32(len(items)-1)
			}
			available := func() float32 {
				space := size.Get().Width
				if overflow() {
					space = max(0, space-28)
				}
				return space
			}
			// A first click can change focus. Keep the title node mounted
			// so MyGo recognizes the next press on it as a double-click.
			click := ui.NewSignal(stripClick{})
			widths := ui.NewMemoFunc(func() []float32 {
				space := available()
				active := a.current.Get()
				if c := click.Get(); c.target != nil && c.target == active {
					active = c.previous
				}
				index := slices.IndexFunc(items, func(item stripItem) bool { return item.active(active) })
				if grouped || islands {
					return stripWidths(space, headers, index, gap)
				}
				current, other := tabWidths(space, len(items))
				ws := make([]float32, len(items))
				for i := range ws {
					ws[i] = other
					if i == index {
						ws[i] = current
					}
				}
				return ws
			}, slices.Equal[[]float32])
			ui.Row().Style(s.Width(available), s.Height(s.Fill), s.Align(s.Center), s.Gap(gap), s.Overflow(s.Clip)).Children(func() {
				for i, item := range items {
					width := func() float32 { return widths.Get()[i] }
					if item.header != nil {
						ui.Dynamic(func() {
							if width() > 0 {
								a.groupHeader(item.header, width(), item.active(a.current.Get()), islands)
							}
						})
					} else {
						ui.Show(func() bool { return width() > 0 }, func() {
							a.tabButton(item.t, item.position, width, i+1 < len(items), click)
						})
					}
				}
			})
			ui.Show(overflow, a.allTabsButton)
		})
	})
}

func (a *app) allTabsButton() {
	label := a.tr("所有标签", "All tabs")
	a.menuTool("chevron-down", label).Label(label).PopoverMenuButton(func(m *ui.Menu) {
		for i, t := range a.tabs {
			m.Item(fmt.Sprintf("%d  %s", i+1, a.stripTitle(t))).Radio(t == a.current.Peek()).OnClick(func() { a.selectTab(t) })
		}
	}, a.menuOptions())
}

var groupColors = []struct {
	zh, en string
	color  s.Color
}{
	{"雾蓝", "Blue", pair("#6483A1", "#8EAAC5")},
	{"鼠尾草绿", "Sage", pair("#638B78", "#8BB49F")},
	{"淡紫", "Lilac", pair("#8675A1", "#AA98C5")},
	{"陶土", "Clay", pair("#A47665", "#C89C89")},
	{"赭黄", "Ochre", pair("#997F4D", "#C7B282")},
}

func (a *app) groupLine(row ui.Element, g *paneGroup) {
	if g == nil {
		return
	}
	row.DrawOver(func(p *ui.Painter, r ui.Rect) {
		r.Y += r.H - 2
		r.H = 2
		p.Fill(r, groupColors[g.color].color, 1)
	})
}

func (a *app) groupHeader(g *paneGroup, width float32, active, islands bool) {
	name := a.groupTitle(g)
	row := ui.Row().Style(s.Width(s.Px(width)), s.Height(tabHeight), s.Align(s.Center), s.NoShrink(true), s.Overflow(s.Clip), s.Background(side))
	if islands {
		row.Style(s.Height(28), s.Radius(6), s.Background(bar))
	}
	if active {
		row.Style(s.Background(selected))
	}
	a.groupLine(row, g)
	a.stripDrop(row, g.focus)
	row.ContextMenu(func(m *ui.Menu) { a.groupMenu(m, g) }).Children(func() {
		symbol, label := "chevron-down", a.tr("折叠分屏组", "Collapse split group")
		if g.folded {
			symbol, label = "chevron-right", a.tr("展开分屏组", "Expand split group")
		}
		ui.ButtonBase().Label(label).Tooltip(label).Style(s.Width(24), s.Height(26), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Hover(s.Background(selected))).OnClick(func() {
			g.folded = !g.folded
			bump(a.revision)
		}).Children(func() { icon(symbol, 14) })
		ui.ButtonBase().Label(name).Tooltip(name).KeepFocus().Drag(g).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Justify(s.Center), s.Hover(s.Background(selected))).OnClick(func() {
			a.selectTab(g.focus)
		}).Children(func() { ui.Text(name).Style(s.SingleLine(true)) })
	})
}
