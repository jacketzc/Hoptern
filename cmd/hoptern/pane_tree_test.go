package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPaneStripReorder(t *testing.T) {
	tabs := []byte("abc1de2")
	moveStripBlock(tabs, 0, 3, 4, 6)
	if string(tabs) != "1deabc2" {
		t.Fatal("right across groups")
	}
	moveStripBlock(tabs, 3, 6, 0, 1)
	if string(tabs) != "abc1de2" {
		t.Fatal("left to standalone")
	}
	moveStripBlock(tabs, 3, 4, 4, 6)
	if string(tabs) != "abcde12" {
		t.Fatal("standalone split group")
	}
}

func TestPaneStripHeaderActions(t *testing.T) {
	a, w, tabs := paneFixture(t, 3)
	one, two, outside := tabs[0], tabs[1], tabs[2]
	a.joinPane(one, two, paneRight)
	a.selectTab(outside)
	w.Frame()
	g := one.group
	name := a.groupTitle(g)
	header := func() ui.Rect {
		t.Helper()
		info, ok := w.AccessByRole(ui.RoleButton, name)
		if !ok || info.Expanded == g.folded || !info.Focusable || info.Bounds.W != 28 || info.Bounds.H != 28 {
			t.Fatal("missing group button or disclosure state", info)
		}
		return info.Bounds
	}
	r := header()
	chip, ok := w.Find("Collapse split group")
	if !ok || chip.W != 16 || chip.H != 16 || chip.Center() != r.Center() {
		t.Fatal("unnamed chip", chip, r)
	}
	w.RightClickAt(r.Center())
	w.Frame()
	if !slices.Contains(w.Menu(), "Group color") || g.folded || a.current.Peek() != outside {
		t.Fatal("secondary press did not open just the group menu", w.Menu())
	}
	w.CloseMenu()
	w.PressButton(r.Center(), 2, 1)
	w.ReleaseButton(r.Center(), 2)
	if g.folded || len(a.tabs) != 3 {
		t.Fatal("middle press acted on group")
	}
	// A drag entirely inside the header must not count as a click.
	w.Drag(r.Center(), ui.Point{X: r.Center().X + 6, Y: r.Center().Y})
	if g.folded {
		t.Fatal("drag toggled header")
	}
	w.ClickAt(ui.Point{X: r.X + 2, Y: r.Center().Y})
	w.Frame()
	if !g.folded || a.current.Peek() != outside || !outside.view.FocusWithin() || g.focus != two {
		t.Fatal("header padding did not fold in place")
	}
	to, ok := w.Find(outside.title())
	if !ok {
		t.Fatal("missing standalone title")
	}
	w.Drag(header().Center(), to.Center())
	w.Frame()
	if !g.folded || a.current.Peek() != outside || !slices.Equal(a.tabs, []*tab{outside, one, two}) {
		t.Fatal("folded group drag changed selection, membership or fold")
	}
	if err := w.Focus(name); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyEnter)
	w.Frame()
	if g.folded || !w.Focused(name) {
		t.Fatal("keyboard expansion lost header focus")
	}
	w.Key(0, ui.KeySpace)
	w.Frame()
	if !g.folded || !w.Focused(name) || a.current.Peek() != outside {
		t.Fatal("keyboard collapse changed workspace or focus")
	}
}

func TestPaneStripHiddenHeaderFocus(t *testing.T) {
	a, w := terminalFixture(t)
	one := attachProbe(t, a, w, false, nil)
	two := attachProbe(t, a, w, false, nil)
	outside := attachProbe(t, a, w, false, nil)
	a.joinPane(one.tab, two.tab, paneRight)
	a.selectTab(outside.tab)
	a.sidebar.Set(false)
	w.Frame()
	name := a.groupTitle(one.group)
	jumpClick(t, w, name)

	// 112 DIP fits the active standalone tab and a folded header,
	// but expanding needs room for at least one member as well.
	w.Resize(toolbarWidth+islandGap+69+28+28+12+112, 520)
	w.Frame()
	w.Frame()
	if err := w.Focus(name); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyEnter)
	w.Frame()
	if _, shown := w.Find(name); shown || one.group.folded || a.current.Peek() != outside.tab {
		t.Fatal("expansion should hide the group and keep the standalone tab active")
	}
	outside.view.Focus()
	w.Frame()
	if !outside.view.FocusWithin() {
		t.Fatal("terminal did not take focus")
	}
	w.Resize(1100, 520)
	w.Frame()
	w.Frame()
	if _, shown := w.Find(name); !shown {
		t.Fatal("expanded group did not reappear")
	}
	if !outside.view.FocusWithin() {
		t.Fatal("reappearing header took focus from the terminal")
	}
	w.Type("x")
	if outside.delta(t) != "x" {
		t.Fatal("terminal lost input after resize")
	}
}

func TestPaneStripGeometry(t *testing.T) {
	a, w, tabs := paneFixture(t, 4)
	a.sidebar.Set(false)
	a.joinPane(tabs[0], tabs[1], paneRight)
	a.joinPane(tabs[2], tabs[3], paneRight)
	g, h := tabs[0].group, tabs[2].group
	a.selectTab(tabs[0])
	w.Frame()
	w.Frame()
	rect := func(label string) ui.Rect {
		t.Helper()
		r, ok := w.Find(label)
		if !ok || r.Empty() {
			t.Fatal("missing strip item", label)
		}
		return r
	}
	if a.groupTitle(g) == a.groupTitle(h) || rect(a.groupTitle(g)).W != 28 || rect(a.groupTitle(h)).W != 28 {
		t.Fatal("groups lost compact, distinct headers")
	}
	h.folded, h.name = true, "QA"
	bump(a.revision)
	w.Frame()
	short := rect(h.name)
	h.name = strings.Repeat("Long group ", 8)
	bump(a.revision)
	w.Frame()
	long := rect(h.name)
	if short.W < 28 || short.W >= long.W || long.W != maxHeaderWidth {
		t.Fatal("named chip widths", short, long)
	}
	h.name = ""
	bump(a.revision)
	w.Frame()
	if rect(a.groupTitle(h)).W != 28 {
		t.Fatal("clearing a name left a wide folded header")
	}
	// 104 DIP inside the two insets and the All tabs control.
	w.Resize(toolbarWidth+islandGap+69+28+28+12+104, 520)
	w.Frame()
	w.Frame()
	for _, active := range tabs[:2] {
		a.selectTab(active)
		w.Frame()
		header, title, all := rect(a.groupTitle(g)), rect(active.title()), rect("All tabs")
		canvas := a.canvas.Bounds()
		if header.X != canvas.X+6 || header.Y+31 != canvas.Y || title.X != header.X+32 || title.Y != header.Y ||
			title.W+24 != 72 || title.X+title.W+24+6 != all.X || all.X+all.W > rect("More").X || rect("More").X+28 > rect("New").X {
			t.Fatal("narrow strip geometry", canvas, header, title, all)
		}
		if _, found := w.Find(a.groupTitle(h)); found {
			t.Fatal("unrelated group displaced active title")
		}
	}
}

func TestPaneStripSingleTab(t *testing.T) {
	a, w, tabs := paneFixture(t, 1)
	a.sidebar.Set(false)
	for _, zoom := range []float32{1, 1.25, 1.5} {
		a.c.SetZoom(zoom)
		w.Resize(300*zoom, 500*zoom)
		w.Frame()
		w.Frame()
		title, ok := w.Find(tabs[0].title())
		closeButton, closeOK := w.Find("Close tab")
		more, moreOK := w.Find("More")
		if !ok || !closeOK || !moreOK || title.X != (toolbarWidth+6)*zoom || title.H != 28*zoom ||
			more.X-closeButton.X-closeButton.W != (6+13)*zoom || title.Y+31*zoom != a.canvas.Bounds().Y*zoom {
			t.Fatal("single tab margins", zoom, title, closeButton, more, a.canvas.Bounds())
		}
	}
}

func TestPaneLayoutEdits(t *testing.T) {
	root := (&paneTree[int]{leaf: 1}).split(1, 2, paneRight)
	if root.vertical || root.first.leaf != 1 || root.second.leaf != 2 || root.percent != 50 {
		t.Fatal("right split")
	}
	if !root.fits(486, 120, 6) || root.fits(485, 120, 6) || root.fits(486, 119, 6) || !root.fits(481, 120, 1) {
		t.Fatal("minimum size or divider ignored")
	}
	root.percent = 40
	left := root.split(1, 3, paneTop)
	four := left.split(2, 4, paneBottom)
	if four.first != left.first || four.second == left.second || root.first.leaf != 1 || four.percent != 40 {
		t.Fatal("unrelated branch or ratio changed")
	}
	if !four.first.vertical || four.first.first.leaf != 3 || four.second.second.leaf != 4 {
		t.Fatal("nested orientation")
	}
	if !four.fits(606, 246, 6) || four.fits(605, 246, 6) || four.fits(606, 245, 6) {
		t.Fatal("nested fit")
	}
	if got, ok := four.neighbor(2); !ok || got != 4 {
		t.Fatal("wrong focus after close")
	}
	if got := four.replace(3, nil); got.first.leaf != 1 || got.second != four.second || got.percent != 40 {
		t.Fatal("did not promote sibling")
	}
	move := four.replace(3, nil).split(4, 3, paneLeft)
	if move.second.second.first.leaf != 3 || move.second.second.second.leaf != 4 {
		t.Fatal("nested move")
	}
	reconnect := move.replace(3, &paneTree[int]{leaf: 5})
	if reconnect.second.second.first.leaf != 5 || reconnect.percent != 40 || reconnect.replace(6, nil) != reconnect {
		t.Fatal("reconnect or stale reference")
	}
	if got, ok := move.neighbor(1); !ok || got != 2 {
		t.Fatal("neighbor subtree")
	}
	if got := root.replace(2, nil); got.leaf != 1 || got.first != nil {
		t.Fatal("last pair")
	}
}

func TestPaneDropEdges(t *testing.T) {
	for _, tc := range []struct {
		x, y float32
		want paneEdge
	}{
		{0, 100, paneLeft}, {398, 100, paneRight}, {200, 5, paneTop}, {200, 199, paneBottom},
		{150, 75, noEdge}, {200, 100, noEdge}, {-1, 170, noEdge}, {400, 1, noEdge}, {1, 200, noEdge},
		{350, 190, paneBottom}, {390, 160, paneRight},
	} {
		if got := dropEdge(tc.x, tc.y, 400, 200); got != tc.want {
			t.Fatalf("at %v,%v got %v want %v", tc.x, tc.y, got, tc.want)
		}
	}
	if dropEdge(0, 0, 0, 0) != noEdge {
		t.Fatal("empty pane")
	}
}

func TestPaneStripBudget(t *testing.T) {
	g, h := &paneGroup{}, &paneGroup{}
	f := &paneGroup{folded: true}
	for _, gap := range []float32{0, stripGap} {
		for _, tabs := range [][]*tab{
			{{}, {}, {}},
			{{group: g}, {group: g}, {group: h}, {group: h}, {}},
			{{group: f}, {group: f}},
			{{}, {group: f}, {group: f}, {group: g}, {group: g}, {}, {group: h}, {group: h}},
		} {
			items, _ := stripItems(tabs)
			for i := range items {
				if items[i].header == h || items[i].header == f {
					items[i].preferred = maxHeaderWidth
				}
			}
			for active, item := range items {
				if item.header != nil && !item.header.folded {
					continue
				}
				for width := float32(1); width <= 1200; width++ {
					ws := stripWidths(width, items, active, gap)
					var used float32
					for i, w := range ws {
						if w == 0 {
							continue
						}
						if used > 0 {
							used += gap
						}
						used += w
						if w < 0 || w > 200 {
							t.Fatalf("invalid width at %v: %v", width, ws)
						}
						if header := items[i].header; header != nil {
							if w < min(width, headerSize) || w > items[i].preferred {
								t.Fatalf("header width at %v: %v", width, ws)
							}
							if !header.folded && !slices.ContainsFunc(ws[i+1:items[i].end], func(w float32) bool { return w > 0 }) {
								t.Fatalf("orphan header at %v: %v", width, ws)
							}
						}
						if width >= 48+headerSize+gap && ws[items[i].start] == 0 {
							t.Fatalf("orphan member at %v: %v", width, ws)
						}
					}
					minimum := float32(56)
					if item.header != nil {
						minimum = headerSize
					} else if item.start != active {
						minimum = 48
					}
					if used > width+.01 || ws[active] < min(minimum, width) {
						t.Fatalf("budget %v gap %v active %d widths %v", width, gap, active, ws)
					}
				}
			}
		}
	}
	items, _ := stripItems([]*tab{{}, {}, {}})
	ws := stripWidths(308, items, 1, 4)
	if ws[0] != 100 || ws[1] != 100 || ws[2] != 100 {
		t.Fatal("Islands spacing", ws)
	}
	items, _ = stripItems([]*tab{{group: g}, {group: g}})
	for _, active := range []int{1, 2} {
		ws = stripWidths(104, items, active, 4)
		if ws[0] != 28 || ws[active] != 72 || ws[3-active] != 0 {
			t.Fatal("active group lost its header", ws)
		}
	}
}
