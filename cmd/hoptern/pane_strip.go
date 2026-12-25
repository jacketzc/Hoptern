package main

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stripItem struct {
	t        *tab
	position int
	header   bool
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
	strip.Children(func() {
		ui.Dynamic(func() {
			a.revision.Get()
			active := a.current.Get()
			islands := a.islands != nil && a.islands.Get()
			space := size.Get().Width
			items := make([]stripItem, 0, len(a.tabs))
			headers := make([]bool, 0, len(a.tabs))
			index, grouped := -1, false
			for i, t := range a.tabs {
				if g := t.group; g != nil {
					grouped = true
					if i == 0 || a.tabs[i-1].group != g {
						if g.folded && active != nil && active.group == g {
							index = len(items)
						}
						items = append(items, stripItem{t: g.focus, header: true})
						headers = append(headers, true)
					}
					if g.folded {
						continue
					}
				}
				if t == active {
					index = len(items)
				}
				items = append(items, stripItem{t: t, position: i + 1})
				headers = append(headers, false)
			}
			gap := float32(0)
			if islands {
				gap = stripGap
			}
			overflow := grouped || len(items) > 1 && space < float32(len(items))*76+gap*float32(len(items)-1)
			if overflow {
				space = max(0, space-28)
			}
			widths := stripWidths(space, headers, index, gap)
			if !grouped && !islands {
				current, other := tabWidths(space, len(items))
				for i := range widths {
					widths[i] = other
					if i == index {
						widths[i] = current
					}
				}
			}
			ui.Row().Style(s.Width(s.Px(space)), s.Height(s.Fill), s.Align(s.Center), s.Gap(gap), s.Overflow(s.Clip)).Children(func() {
				for i, item := range items {
					if widths[i] == 0 {
						continue
					}
					if item.header {
						a.groupHeader(item.t.group, widths[i], i == index, islands)
					} else {
						a.tabButton(item.t, item.position, widths[i], item.t == active, i+1 < len(items))
					}
				}
			})
			if overflow {
				a.allTabsButton()
			}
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
		ui.ButtonBase().Label(name).Tooltip(name).Drag(g).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Justify(s.Center), s.Hover(s.Background(selected))).OnClick(func() {
			a.selectTab(g.focus)
		}).Children(func() { ui.Text(name).Style(s.SingleLine(true)) })
	})
}
