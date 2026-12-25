package main

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func paneFixture(t *testing.T, n int) (*app, *ui.Tester, []*tab) {
	t.Helper()
	a, w := fixtureWindow(t)
	var tabs []*tab
	for i := range n {
		id := fmt.Sprintf("test-pane-%d", i)
		v, _ := a.newTab(profile.Profile{ID: id, Name: id}, nil)
		tabs = append(tabs, v)
	}
	w.Frame()
	w.Frame()
	return a, w, tabs
}

func TestPaneWorkspaceDrag(t *testing.T) {
	a, w, tabs := paneFixture(t, 3)
	left, center, right := tabs[0], tabs[1], tabs[2]
	a.selectTab(center)
	w.Frame()
	rect := func(v *tab) ui.Rect {
		t.Helper()
		r, ok := w.Find(v.title())
		if !ok || r.Empty() {
			t.Fatal("missing title")
		}
		return r
	}
	l, r := rect(left), rect(right)
	if l.H != 28 || r.H != 28 || r.X-l.X != 408 {
		t.Fatal("Islands tab geometry", l, r)
	}
	box := center.view.Bounds()
	at := ui.Point{X: box.X + box.W - 10, Y: box.Center().Y}
	w.Drag(l.Center(), box.Center())
	w.PressButton(l.Center(), 0, 1)
	w.MoveTo(at)
	if center.group != nil || a.current.Peek() != center {
		t.Fatal("early drop")
	}
	w.Key(0, ui.KeyEscape)
	w.ReleaseButton(at, 0)
	if left.group != nil || center.group != nil {
		t.Fatal("Escape committed a drag")
	}
	w.Drag(l.Center(), at)
	w.Frame()
	g := center.group
	if g == nil || g != left.group || g.root.second.leaf != left || a.current.Peek() != left {
		t.Fatal("right drop")
	}
	if left.view.Bounds().X-center.view.Bounds().X-center.view.Bounds().W != 8 {
		t.Fatal("gap or reserved focus borders")
	}
	w.ClickAt(center.view.Bounds().Center())
	w.Frame()
	if a.current.Peek() != center || !center.view.FocusWithin() {
		t.Fatal("pane did not take focus")
	}
	pos := rect(center).Center()
	// MyGo restarts the click count on a different target. Send both
	// presses to the title, even when the pane already has focus.
	w.ClickAt(pos)
	if g.maximized != nil || !left.view.Valid() {
		t.Fatal("single click maximized the pane")
	}
	w.PressButton(pos, 0, 2)
	w.ReleaseButton(pos, 0)
	w.Frame()
	if g.maximized != center || left.view.Valid() {
		t.Fatal("double-click maximize")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyEnter)
	w.Frame()
	if g.maximized != nil || !left.view.Valid() {
		t.Fatal("restore shortcut")
	}
	pos = rect(left).Center()
	w.ClickAt(pos)
	if a.current.Peek() != left || g.maximized != nil {
		t.Fatal("first click should only select the inactive member")
	}
	w.PressButton(pos, 0, 2)
	w.ReleaseButton(pos, 0)
	if g.maximized != left || center.view.Valid() {
		t.Fatal("double-click on initially inactive member")
	}
	pos = rect(center).Center()
	w.ClickAt(pos)
	if a.current.Peek() != center || !center.view.Valid() || g.maximized != nil {
		t.Fatal("first click did not reveal hidden member")
	}
	w.ClickCount(pos, 2)
	if g.maximized != center || left.view.Valid() {
		t.Fatal("double-click on initially hidden member")
	}
	w.ClickAt(pos)
	w.ClickCount(pos, 2)
	if g.maximized != nil || !left.view.Valid() {
		t.Fatal("double-click restore")
	}
	jumpClick(t, w, "Collapse split group")
	if _, shown := w.Find(left.title()); shown || !left.view.Valid() || !center.view.Valid() {
		t.Fatal("fold changed the visible panes")
	}
	jumpClick(t, w, "All tabs")
	jumpClick(t, w, "2  "+a.stripTitle(left))
	w.Frame()
	if a.current.Peek() != left || !left.view.FocusWithin() {
		t.Fatal("folded member was not reachable")
	}
	jumpClick(t, w, "Expand split group")
	w.Key(ui.Ctrl, ui.KeyTab)
	w.Frame()
	if a.current.Peek() != right {
		t.Fatal("incorrect tab order")
	}
	pos = rect(center).Center()
	w.PressButton(pos, 2, 1)
	w.ReleaseButton(pos, 2)
	w.Frame()
	if left.group != nil || len(a.tabs) != 2 || a.current.Peek() != right {
		t.Fatal("middle close did not promote sibling")
	}
}

func TestPaneNarrowDoubleClick(t *testing.T) {
	for _, layout := range []string{layoutIslands, layoutClassic} {
		t.Run(layout, func(t *testing.T) { testNarrowDoubleClick(t, layout) })
	}
}

func testNarrowDoubleClick(t *testing.T, layout string) {
	a, w, tabs := paneFixture(t, 8)
	first, second := tabs[0], tabs[1]
	a.joinPane(first, second, paneRight)
	a.selectTab(first)
	a.islands.Set(layout == layoutIslands)
	a.sidebar.Set(false)
	// 422 DIP strip including All tabs, plus the toolbar and workspace tools.
	extra := float32(toolbarWidth + 69 + 28) // includes the reconnect slot
	if layout == layoutIslands {
		extra += islandGap
	}
	w.Resize(422+extra, 520)
	w.Frame()
	w.Frame()
	title, ok := w.Find(second.title())
	if !ok || title.W >= 48 {
		t.Fatal("missing narrow member", title)
	}
	start := a.canvas.Bounds().X
	overflow, ok := w.Find("All tabs")
	if !ok || overflow.X+overflow.W-start != 422 {
		t.Fatal("unexpected strip width", overflow.X+overflow.W-start)
	}
	at := title.Center()
	if layout == layoutIslands {
		at.X = start + 203
	}
	if !title.Contains(at) {
		t.Fatal("review point missed the inactive title")
	}
	w.ClickAt(at)
	w.Frame()
	if a.current.Peek() != second || second.group.maximized != nil {
		t.Fatal("first click did not select member")
	}
	w.PressButton(at, 0, 2)
	w.ReleaseButton(at, 0)
	w.Frame()
	if !slices.Equal(a.tabs, tabs) || second.group == nil || second.group.maximized != second || first.view.Valid() {
		t.Fatalf("narrow double-click should maximize without closing any of the eight tabs, got %d", len(a.tabs))
	}

	// A single click must still allow normal close once the pointer moves.
	title, ok = w.Find(first.title())
	if !ok {
		t.Fatal("missing hidden member")
	}
	w.ClickAt(title.Center())
	if layout == layoutClassic {
		w.MoveTo(first.view.Bounds().Center())
	} else {
		w.MoveTo(ui.Point{X: title.Center().X + 6, Y: title.Center().Y})
	}
	w.Frame()
	closeButton, ok := w.Find("Close tab")
	if !ok || a.current.Peek() != first {
		t.Fatal("active close button did not return")
	}
	w.ClickAt(closeButton.Center())
	if !slices.Equal(a.tabs, tabs[1:]) {
		t.Fatal("deliberate close did not remove only the selected tab")
	}
}

func TestPaneCloseKeyModifiers(t *testing.T) {
	a, w, tabs := paneFixture(t, 2)
	a.joinPane(tabs[0], tabs[1], paneRight)
	w.Frame()
	if err := w.Focus("Close tab"); err != nil {
		t.Fatal(err)
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyEnter)
	w.Frame()
	if !slices.Equal(a.tabs, tabs) || tabs[1].group == nil || tabs[1].group.maximized != tabs[1] {
		t.Fatal("focused close button intercepted maximize")
	}
	if err := w.Focus("Close tab"); err != nil {
		t.Fatal(err)
	}
	w.Key(ui.Shift, ui.KeySpace)
	w.Key(ui.Shift, ui.KeyEnter)
	if len(a.tabs) != 2 {
		t.Fatal("modified activation closed a tab")
	}
	w.Key(0, ui.KeySpace)
	if len(a.tabs) != 1 {
		t.Fatal("plain Space did not close one tab")
	}
	w.Frame()
	if err := w.Focus("Close tab"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyEnter)
	if len(a.tabs) != 0 {
		t.Fatal("plain Enter did not close the last tab")
	}
}

func TestPaneDragCancelFocus(t *testing.T) {
	for _, kind := range []string{"escape", "center", "outside", "group", "find"} {
		t.Run(kind, func(t *testing.T) {
			a, w := terminalFixture(t)
			one, two := attachProbe(t, a, w, false, nil), attachProbe(t, a, w, true, nil)
			a.joinPane(one.tab, two.tab, paneRight)
			w.Frame()
			w.Frame()
			label := one.title()
			if kind == "group" {
				label = a.groupTitle(one.group)
			}
			from, ok := w.Find(label)
			if !ok || !two.view.FocusWithin() {
				t.Fatal("missing drag source or terminal focus")
			}
			if kind == "find" {
				w.Key(ui.Ctrl|ui.Shift, ui.KeyF)
				w.Frame()
				if !w.Focused("Find in terminal") {
					t.Fatal("find field did not take focus")
				}
			}
			to := two.view.Bounds().Center()
			escape := kind == "escape" || kind == "find"
			if escape {
				to.Y = two.view.Bounds().Y + 10
			}
			if kind == "outside" {
				to.X = 10
			}
			root := one.group.root
			w.PressButton(from.Center(), 0, 1)
			w.MoveTo(to)
			if escape {
				w.Key(0, ui.KeyEscape)
			}
			w.ReleaseButton(to, 0)
			w.Frame()
			if a.current.Peek() != two.tab || two.group.root != root {
				t.Fatal("canceled drag changed selection or layout")
			}
			w.Type("x")
			if kind == "find" {
				if !w.Focused("Find in terminal") || two.findState.text.Peek() != "x" || one.delta(t) != "" || two.delta(t) != "" {
					t.Fatal("canceled drag lost find focus or leaked input")
				}
			} else if !two.view.FocusWithin() || one.delta(t) != "" || two.delta(t) != "x" {
				t.Fatal("input did not reach the original terminal alone")
			}
		})
	}
}

func TestPaneWorkspaceLifecycle(t *testing.T) {
	a, w, tabs := paneFixture(t, 5)
	one, two, three, four, five := tabs[0], tabs[1], tabs[2], tabs[3], tabs[4]
	a.joinPane(one, two, paneRight)
	a.joinPane(three, four, paneBottom)
	a.joinPane(three, five, paneRight)
	w.Frame()
	g, h := one.group, three.group
	if g == nil || h == nil || h == g {
		t.Fatal("missing groups")
	}
	a.reorderTabs(three, one, true)
	if !slices.Equal(a.tabs, []*tab{three, five, four, one, two}) {
		t.Fatal("group order")
	}
	a.reorderTabs(one, two, false)
	if a.tabs[3] != two || g.root.first.leaf != one {
		t.Fatal("strip reordered panes")
	}
	a.selectTab(one)
	w.Frame()
	a.joinPane(two, five, paneBottom)
	a.joinPane(one, three, paneTop)
	w.Frame()
	if g.root.first.first.leaf != three || g.root.second.second.leaf != five || four.group != nil || len(a.members(g)) != 4 {
		t.Fatal("cross-group move")
	}
	a.maximizePane(five)
	a.selectTab(four)
	w.Frame()
	a.selectTab(g.focus)
	w.Frame()
	if g.maximized != five || !five.view.Valid() || two.view.Valid() {
		t.Fatal("maximize did not survive switch")
	}
	a.selectTab(three)
	w.Frame()
	if g.maximized != nil || !two.view.Valid() {
		t.Fatal("hidden selection")
	}
	three.failed.Set(true)
	replaced, _ := a.newTab(three.p, three)
	w.Frame()
	if g.root.first.first.leaf != replaced || replaced.group != g || three.group != nil || g.focus != replaced {
		t.Fatal("reconnect slot")
	}
	a.closeTab(replaced)
	w.Frame()
	if a.current.Peek() != one || g.root.first.leaf != one {
		t.Fatal("neighbor focus")
	}
	a.releasePane(two)
	if two.group != nil || len(a.members(g)) != 2 {
		t.Fatal("release member")
	}
	a.closeGroup(g)
	w.Frame()
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if len(a.tabs) != 4 || one.group != g {
		t.Fatal("cancel closed terminals")
	}
	a.closeGroup(g)
	w.Frame()
	jumpClick(t, w, "Close split group")
	if !slices.Equal(a.tabs, []*tab{four, two}) {
		t.Fatal("group close affected other tabs")
	}
	a.joinPane(four, two, paneRight)
	a.ungroup(four.group)
	if len(a.tabs) != 2 || four.group != nil || two.group != nil {
		t.Fatal("ungroup disposed terminals")
	}
}

func TestPaneWorkspaceLimits(t *testing.T) {
	a, w, tabs := paneFixture(t, 3)
	x, y, z := tabs[0], tabs[1], tabs[2]
	a.joinPane(x, y, paneRight)
	w.Frame()
	a.sidebar.Set(false)
	w.Frame()
	divider, ok := w.Find("Divider")
	if !ok || divider.W != 6 {
		t.Fatal("missing divider")
	}
	w.Drag(divider.Center(), ui.Point{X: divider.Center().X + 70, Y: divider.Center().Y})
	w.Frame()
	ratio := x.group.root.percent
	if ratio <= 50 {
		t.Fatal("ratio unchanged")
	}
	a.selectTab(z)
	w.Frame()
	a.selectTab(x)
	w.Frame()
	if x.group.root.percent != ratio {
		t.Fatal("ratio lost")
	}
	a.islands.Set(false)
	w.Frame()
	w.Frame()
	divider, ok = w.Find("Divider")
	if !ok || divider.W != 1 {
		t.Fatal("Classic divider")
	}
	at := divider.Center()
	at.X -= 2
	w.ClickAt(at)
	if !w.Focused("Divider") || x.group.root.percent != ratio {
		t.Fatal("Classic divider grip missed or reset on the first click")
	}
	w.PressButton(at, 0, 2)
	w.ReleaseButton(at, 0)
	w.Frame()
	if x.group.root.percent != 50 {
		t.Fatal("divider hit area or double-click reset")
	}
	divider, _ = w.Find("Divider")
	at = divider.Center()
	at.X += 2
	w.Drag(at, ui.Point{X: at.X + 30, Y: at.Y})
	if x.group.root.percent <= 50 {
		t.Fatal("Classic divider grip missed on second pane")
	}
	w.Resize(430, 300)
	w.Frame()
	old := x.group.root
	x.local = &localConfig{path: testShell(), dir: t.TempDir()}
	a.joinPane(x, z, paneBottom)
	a.reopenAt(x, false, paneRight)
	if z.group != nil || len(a.tabs) != 3 || old != x.group.root {
		t.Fatal("compressed layout changed or a new shell was allocated")
	}
	w.Resize(1500, 900)
	w.Frame()
	for _, page := range []*tab{{files: &filePage{}}, {mappingFilter: ui.NewSignal("")}, {queueView: &queueView{}}} {
		a.tabs = append(a.tabs, page)
		if a.splitCandidate(x, page, paneBottom) != nil || a.splitCandidate(page, x, paneRight) != nil {
			t.Fatal("nonterminal accepted")
		}
		a.tabs = a.tabs[:len(a.tabs)-1]
	}
}

func TestPaneBindings(t *testing.T) {
	win, linux := paneDefaults("windows"), paneDefaults("linux")
	if win[0].key != "Ctrl+Alt+Right" || win[1].key != "Ctrl+Alt+Down" || linux[0].key != "" || linux[1].key != "" {
		t.Fatal("platform split defaults")
	}
	for _, c := range win {
		if !binding(map[string]string{c.id: ""}, c).IsZero() {
			t.Fatal("cannot clear pane binding")
		}
	}
	keys := map[string]string{"local": "Ctrl+Shift+Enter"}
	if !binding(keys, win[2]).IsZero() || validateKeys(keys) != nil {
		t.Fatal("upgrade overrode an existing shortcut")
	}
	keys["maximizePane"] = "Ctrl+Shift+Enter"
	if validateKeys(keys) == nil {
		t.Fatal("duplicate accepted")
	}
	a, w, tabs := paneFixture(t, 2)
	a.joinPane(tabs[0], tabs[1], paneRight)
	a.data.Settings.Keys = map[string]string{"ungroup": "Ctrl+Alt+U"}
	bump(a.treeRev)
	w.Frame()
	w.Key(ui.Ctrl|ui.Alt, ui.KeyU)
	w.Frame()
	if tabs[1].group != nil || len(a.tabs) != 2 {
		t.Fatal("custom ungroup")
	}
}

func TestPaneVerticalGrip(t *testing.T) {
	a, w := terminalFixture(t)
	a.sidebar.Set(false)
	a.islands.Set(false)
	top, bottom := attachProbe(t, a, w, false, nil), attachProbe(t, a, w, true, nil)
	a.joinPane(top.tab, bottom.tab, paneBottom)
	w.Frame()
	divider, ok := w.Find("Divider")
	if !ok || divider.H != 1 {
		t.Fatal("missing horizontal divider")
	}
	at := divider.Center()
	at.Y += 2.75
	w.Drag(at, ui.Point{X: at.X, Y: at.Y + 30})
	w.Frame()
	if top.group.root.percent <= 50 {
		t.Fatal("grip intercepted by lower terminal")
	}
	divider, _ = w.Find("Divider")
	at = divider.Center()
	at.Y -= 2.75
	w.ClickAt(at)
	w.ClickCount(at, 2)
	if top.group.root.percent != 50 {
		t.Fatal("vertical split did not reset")
	}
}

func TestPaneTerminalIsolation(t *testing.T) {
	a, w := terminalFixture(t)
	one, two := attachProbe(t, a, w, false, nil), attachProbe(t, a, w, true, nil)
	a.joinPane(one.tab, two.tab, paneRight)
	w.Frame()
	w.Frame()
	first, second := one.view, two.view
	one.term.Feed([]byte("match\r\n"))
	w.ClickAt(first.Bounds().Center())
	w.Type("a")
	w.Frame()
	if one.delta(t) != "a" || two.delta(t) != "" || first != one.view || second != two.view {
		t.Fatal("input or focus isolation")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	w.Frame()
	w.Type("match")
	w.Frame()
	a.maximizePane(two.tab)
	w.Frame()
	one.term.Feed([]byte("background\r\n"))
	w.Type("b")
	w.Frame()
	if one.delta(t) != "" || two.delta(t) != "b" {
		t.Fatal("hidden input")
	}
	a.maximizePane(two.tab)
	w.Frame()
	if !one.find.Peek() || one.findState.text.Peek() != "match" || len(exactRows(one.term, "background")) != 1 || !two.view.FocusWithin() {
		t.Fatal("lost search, background output or focus")
	}
}

func TestPaneDuplicateSessions(t *testing.T) {
	a, w := terminalFixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ENV", "")
	t.Setenv("HISTFILE", os.DevNull)
	peer := loopbackFiles(t, a.dir)
	t.Cleanup(a.ssh.Close)
	a.data = a.data.With(peer.Profile, false)
	a.open(peer.Profile, nil)
	first := a.current.Peek()
	mappingWait(t, w, func() bool { return first.term != nil })
	a.reopenAt(first, false, paneRight)
	second := a.current.Peek()
	mappingWait(t, w, func() bool { return second.term != nil })
	if first.group == nil || first.group != second.group || second.term == first.term || first.generation != second.generation || peer.shells.Load() != 2 {
		t.Fatal("SSH duplicate did not use independent channels")
	}
	cfg := localConfig{path: testShell(), dir: home}
	if runtime.GOOS == "windows" {
		cfg.args = []string{"/D", "/Q"}
	}
	local := a.startLocal(cfg, nil)
	mappingWait(t, w, func() bool { return local.term != nil })
	a.reopenAt(local, false, paneBottom)
	clone := a.current.Peek()
	mappingWait(t, w, func() bool { return clone.term != nil })
	if local.term == clone.term || local.output.terminalStream == clone.output.terminalStream || local.group == nil || local.group != clone.group || !slices.Equal(local.local.args, clone.local.args) || clone.local.dir != local.local.dir {
		t.Fatal("local duplicate configuration or PTY")
	}
	a.joinPane(first, clone, paneBottom)
	w.Frame()
	if local.group != nil || clone.group != first.group || peer.shells.Load() != 2 {
		t.Fatal("move launched a shell")
	}
	a.closeTab(second)
	w.Frame()
	if first.failed.Peek() || clone.failed.Peek() || local.failed.Peek() {
		t.Fatal("close stopped a sibling")
	}
	g, process := first.group, clone.output.terminalStream
	first.term.Feed([]byte("retained\r\n"))
	a.ssh.Retire(first.actual, first.generation)()
	mappingWait(t, w, func() bool { return first.failed.Peek() })
	if first.group != g || len(exactRows(first.term, "retained")) != 1 {
		t.Fatal("disconnect lost pane or history")
	}
	a.reopen(first, true)
	next := a.current.Peek()
	mappingWait(t, w, func() bool { return next.term != nil })
	if next == first || next.group != g || g.root.first.leaf != next || next.generation == first.generation || peer.shells.Load() != 3 || clone.output.terminalStream != process {
		t.Fatal("reconnect changed layout or sibling session")
	}
}

func TestPaneClickDuringUpdate(t *testing.T) {
	for _, event := range []string{"attach", "reconnect", "local title", "selected title", "disconnect"} {
		t.Run(event, func(t *testing.T) {
			failed := event == "reconnect" || event == "disconnect"
			n, space := 8, float32(422)
			if failed {
				n, space = 4, 500
			}
			a, w, tabs := paneFixture(t, n)
			first, second := tabs[0], tabs[1]
			if failed {
				first, second = tabs[2], tabs[3]
			}
			a.joinPane(first, second, paneRight)
			a.selectTab(first)
			a.sidebar.Set(false)
			second.failed.Set(event == "reconnect")
			w.Resize(space+toolbarWidth+69+28+islandGap, 520)
			w.Frame()
			w.Frame()
			title, ok := w.Find(second.title())
			if !ok || title.Empty() {
				t.Fatal("missing member")
			}
			at := title.Center()
			if !failed {
				at.X = a.canvas.Bounds().X + 203
			}
			if !title.Contains(at) {
				t.Fatal("missed member", title, at)
			}
			w.ClickAt(at)
			w.Frame()
			if a.current.Peek() != second {
				t.Fatal("first press missed member")
			}
			if !failed {
				if event == "selected title" {
					second.label = "Local · pwsh.exe"
				}
				if event == "local title" {
					tabs[7].label = "Local · pwsh.exe"
				}
				bump(a.revision)
				w.Frame()
			}
			if event == "disconnect" {
				tabs[0].failed.Set(true)
				w.Frame()
			}
			w.PressButton(at, 0, 2)
			w.ReleaseButton(at, 0)
			w.Frame()
			if !slices.Equal(a.tabs, tabs) || second.group == nil || second.group.maximized != second {
				t.Fatalf("second press lost member or missed maximize, %d tabs", len(a.tabs))
			}
		})
	}
}
