package main

import (
	"fmt"
	"math"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stripItem struct {
	t         *tab
	position  int
	header    *paneGroup
	start     int     // header index, or own index for a standalone tab
	end       int     // exclusive end of a header's range
	preferred float32 // measured header width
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

var groupText = s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.SingleLine(true))

func headerWidth(name string) float32 {
	if name == "" {
		return headerSize
	}
	w := ui.ShapeText(name, groupText, 0).Width
	return min(maxHeaderWidth, max(headerSize, float32(math.Ceil(float64(w)))+16))
}

func stripItems(tabs []*tab) ([]stripItem, bool) {
	items := make([]stripItem, 0, len(tabs))
	grouped := false
	for i, t := range tabs {
		start := len(items)
		if g := t.group; g != nil {
			grouped = true
			if i == 0 || tabs[i-1].group != g {
				items = append(items, stripItem{header: g, start: start, end: start + 1, preferred: headerWidth(g.name)})
			} else {
				start = items[start-1].start
			}
			if g.folded {
				continue
			}
			items[start].end++
		}
		items = append(items, stripItem{t: t, position: i + 1, start: start})
	}
	return items, grouped
}

func (a *app) tabStrip() {
	strip := ui.Row().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.Height(s.Fill), s.Align(s.Center))
	size := strip.Size()
	// Preserve the title nodes and the pending click when a background
	// shell attaches. Only changes to the strip itself require new nodes.
	type entry struct {
		tab       *tab
		group     *paneGroup
		groupName string
		folded    bool
		color     int
	}
	structure := ui.NewMemoFunc(func() []entry {
		a.revision.Get()
		keys := make([]entry, len(a.tabs))
		for i, t := range a.tabs {
			keys[i] = entry{tab: t, group: t.group}
			if g := t.group; g != nil {
				keys[i].groupName, keys[i].folded, keys[i].color = g.name, g.folded, g.color
			}
		}
		return keys
	}, slices.Equal[[]entry])
	strip.Children(func() {
		var refocus *paneGroup
		ui.Dynamic(func() {
			structure.Get()
			islands := a.islands != nil && a.islands.Get()
			items, grouped := stripItems(a.tabs)
			var gap, inset float32
			if islands {
				gap, inset = stripGap, islandGap
			}
			inner := func() float32 { return max(0, size.Get().Width-2*inset) }
			overflow := func() bool {
				return grouped || len(items) > 1 && inner() < float32(len(items))*76+gap*float32(len(items)-1)
			}
			available := func() float32 {
				space := inner()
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
					return stripWidths(space, items, index, gap)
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
			tabAt := func(i int) {
				width := func() float32 { return widths.Get()[i] }
				ui.Show(func() bool { return width() > 0 }, func() {
					a.tabButton(items[i].t, items[i].position, width, i+1 < len(items), click)
				})
			}
			// Only keyboard activation transfers focus to the rebuilt
			// button. A pointer click leaves the workspace focused.
			restore := refocus
			refocus = nil
			headerAt := func(i int) {
				g := items[i].header
				width := func() float32 { return widths.Get()[i] }
				ui.Show(func() bool { return width() > 0 }, func() {
					button := a.groupHeader(g, width)
					button.OnClick(func() {
						if button.Focused() {
							refocus = g
						}
						g.folded = !g.folded
						bump(a.revision)
					})
					if restore == g {
						button.Focus()
					}
				})
			}
			ui.Row().Style(s.Width(available), s.MarginX(inset), s.NoShrink(true), s.Height(s.Fill), s.Align(s.Center), s.Gap(gap), s.Overflow(s.Clip)).Children(func() {
				for i, item := range items {
					if item.start != i {
						continue
					}
					if item.header == nil {
						tabAt(i)
						continue
					}
					ui.Show(func() bool {
						return slices.ContainsFunc(widths.Get()[i:item.end], func(w float32) bool { return w > 0 })
					}, func() {
						row := ui.Row().Style(s.Height(s.Fill), s.Align(s.Center), s.Gap(gap), s.NoShrink(true))
						a.groupLine(row, item.header, islands)
						row.Children(func() {
							headerAt(i)
							for j := i + 1; j < item.end; j++ {
								tabAt(j)
							}
						})
					})
				}
			})
			// Only restore during this rebuild. A hidden header may
			// mount through ui.Show much later, after a resize.
			restore = nil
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

// Paint one stroke on the enclosing row. Its layout tracks the visible
// members, including their gaps, even as the strip changes size.
func (a *app) groupLine(row ui.Element, g *paneGroup, islands bool) {
	row.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if !islands {
			// Classic has no gap between adjacent groups.
			r.X += 2
			r.W -= 4
		}
		r.Y += r.H - 2
		r.H = 2
		p.Fill(r, groupColors[g.color].color, 1)
	})
}

func (a *app) groupHeader(g *paneGroup, width func() float32) ui.Element {
	name := a.groupTitle(g)
	action := a.tr("折叠分屏组", "Collapse split group")
	if g.folded {
		action = a.tr("展开分屏组", "Expand split group")
	}
	active := func() bool {
		t := a.current.Get()
		return g.folded && t != nil && t.group == g
	}
	button := ui.ButtonBase().Label(name).Description(action).Expanded(!g.folded).
		Tooltip(name+" · "+action).KeepFocus().Drag(g).
		Style(s.Width(width), s.Height(headerSize), s.Radius(6), s.Overflow(s.Clip),
			s.Hover(s.Background(border)), s.When(active, s.Background(selected), s.BorderWidth(1), s.BorderColor(accent)))
	a.stripDrop(button, g.focus)
	return button.ContextMenu(func(m *ui.Menu) { a.groupMenu(m, g) }).Children(func() {
		chip := ui.Box().Label(action).AccessHidden(true).Style(s.Background(groupColors[g.color].color), s.Radius(4))
		if g.name == "" {
			chip.Style(s.Width(16), s.Height(16))
			return
		}
		chip.Style(s.Width(func() float32 { return width() - 8 }), s.Height(20), s.Justify(s.Center), s.PaddingX(4)).Children(func() {
			ui.Text(g.name).Style(groupText, s.TextColor(s.Hex("#101318")))
		})
	})
}
