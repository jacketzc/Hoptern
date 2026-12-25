package main

import (
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Focus is independent of the visible tree. An attach invalidates only
// the corresponding leaf, and strip edits don't remount the tree.
func (a *app) workspaceContent() {
	a.canvas = ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip))
	a.canvas.Children(func() {
		type visible struct {
			single    *tab
			root      *pane
			maximized bool
		}
		ui.DynamicOn(func() visible {
			a.revision.Get()
			t := a.current.Get()
			if t != nil && t.group != nil {
				if t.group.maximized == t {
					return visible{single: t, maximized: true}
				}
				return visible{root: t.group.root}
			}
			return visible{single: t}
		}, func(v visible) {
			switch {
			case v.root != nil:
				a.renderPanes(v.root)
			case v.single == nil:
				a.welcome()
			case v.single.terminalTab():
				a.paneView(v.single)
			default:
				a.workspacePage(v.single)
			}
		})
	})
}

func (a *app) renderPanes(p *pane) {
	if p.first == nil {
		a.paneView(p.leaf)
		return
	}
	split := ui.SplitPercent
	if p.vertical {
		split = ui.SplitVerticalPercent
	}
	ratio := ui.NewSignal(p.percent)
	ui.Watch(ratio.Get, func(v, _ float32) { p.percent = v })
	sp := split(ratio, func() { a.renderPanes(p.first) }, func() { a.renderPanes(p.second) }).Reset(50)
	sp.Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(border), s.When(a.islands.Get, s.Background(bar)))
	ui.Effect(func() {
		if a.islands.Get() {
			sp.Gap(islandGap)
		} else {
			sp.Gap(1)
		}
	})
}

func (a *app) paneView(t *tab) {
	box := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.MinWidth(0), s.Background(bg), s.Overflow(s.Clip))
	if t.group != nil {
		box.Style(s.BorderWidth(1), s.BorderColor(func() s.Color {
			if a.current.Get() == t {
				return accent
			}
			return s.Transparent
		}), s.When(a.islands.Get, s.Radius(5)))
	}
	a.paneDrop(box, t)
	// Let the find field and other controls keep their keyboard focus.
	ui.Watch(box.FocusWithin, func(in, _ bool) {
		if in && t.group != nil && a.current.Peek() != t && a.liveTab(t) {
			t.group.focus = t
			a.current.Set(t)
		}
	})
	box.Children(func() {
		type viewKey struct {
			stream     *terminal.Terminal
			rightPaste bool
			findKey    string
		}
		ui.DynamicOn(func() viewKey {
			a.revision.Get()
			return viewKey{t.term, a.data.Settings.RightPaste, a.keyText("find")}
		}, func(k viewKey) {
			if k.stream == nil {
				t.view = ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(12), s.Padding(12)).
					Focusable().OnClick(func() { a.selectTab(t) }).Children(func() {
					ui.Text(t.state)
					ui.Show(t.failed, func() { ui.Button(a.tr("重连", "Reconnect")).OnClick(func() { a.reopen(t, true) }) })
				})
				t.view.ContextMenu(func(m *ui.Menu) { a.paneMenuItems(m, t) })
				a.sshDropTarget(t.view, t)
			} else {
				a.findBar(t)
				t.view = a.terminalView(t).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).
					OnPointer(func(e ui.PointerEvent) {
						if e.Kind == ui.PointerPress && a.current.Peek() != t {
							a.selectTab(t)
						}
					}).OnMenuPress(func(ui.Point) { a.selectTab(t) })
				if f := t.findState; f != nil && f.direct.Peek() != "" {
					t.view.DrawOver(f.navigation.drawCurrent)
				}
				a.terminalMenu(t)
			}
			if t.group != nil {
				// MyGo tests the second child before the divider. Leave its
				// 6 DIP grip exposed on the leading edges of Classic panes.
				t.view.HitTest(func(x, y float32, _ ui.Rect) bool {
					if a.islands.Peek() {
						return true
					}
					pane, canvas := box.Bounds(), a.canvas.Bounds()
					const overlap = (6 - 1) / 2.0
					return (pane.X == canvas.X || x >= pane.X+overlap) &&
						(pane.Y == canvas.Y || y >= pane.Y+overlap)
				})
			}
			if a.current.Peek() == t && !t.find.Peek() && !a.modal.Peek() {
				t.view.Focus()
			}
		})
	})
}

func (a *app) paneDrop(box ui.Element, target *tab) {
	preview := ui.NewSignal(noEdge)
	edgeAt := func(at ui.Point) paneEdge {
		r := box.Bounds()
		return dropEdge(at.X-r.X, at.Y-r.Y, r.W, r.H)
	}
	box.OnDragMove(func(from *tab, at ui.Point) {
		edge := edgeAt(at)
		if a.splitCandidate(target, from, edge) == nil {
			edge = noEdge
		}
		preview.Set(edge)
	}).OnDragOver(func(_ *tab, in bool) {
		if !in {
			preview.Set(noEdge)
		}
	}).OnDrop(func(from *tab, at ui.Point) {
		preview.Set(noEdge)
		if edge := edgeAt(at); a.splitCandidate(target, from, edge) != nil {
			a.joinPane(target, from, edge)
		}
	}).DrawOver(func(p *ui.Painter, r ui.Rect) {
		switch preview.Peek() {
		case paneLeft:
			r.W /= 2
		case paneRight:
			r.W /= 2
			r.X += r.W
		case paneTop:
			r.H /= 2
		case paneBottom:
			r.H /= 2
			r.Y += r.H
		default:
			return
		}
		p.Fill(r, accent.Alpha(.28), 4)
		p.Border(r, accent, 1, 4)
	})
	ui.Watch(preview.Get, func(_, _ paneEdge) { box.Repaint() })
}
