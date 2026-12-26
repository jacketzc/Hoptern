package main

import (
	"fmt"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type warning struct {
	mappingID string
	taskID    string
	editDir   string
	text      string
}

func (a *app) warn(text string) { a.addWarning(warning{text: text}) }

// A warning can outlive its source (e.g. a deleted forwarding rule).
// Keep only unacknowledged problems. A transient message may cover one
// briefly, but neither its timer nor its close button acknowledges it.
func (a *app) addWarning(w warning) {
	pending := a.warnings.Peek()
	if i := slices.Index(pending, w); i >= 0 {
		pending = slices.Delete(pending, i, i+1)
	}
	a.warnings.Set(append(pending, w))
	if a.notice.Peek().text != "" {
		a.notice.Set(message{})
	}
}

func (a *app) feedback() {
	// Each publication has its own identity, even when the text repeats.
	current := ui.NewMemo(func() *message {
		m := a.notice.Get()
		if m.text == "" {
			if pending := a.warnings.Get(); len(pending) > 0 {
				m = failure(pending[len(pending)-1].text)
			}
		}
		return &m
	})
	dismiss := func(shown *message) {
		if current.Peek() != shown {
			return
		}
		if a.notice.Peek().text != "" {
			a.notice.Set(message{})
		} else if pending := a.warnings.Peek(); len(pending) > 0 {
			a.warnings.Set(slices.Delete(pending, len(pending)-1, len(pending)))
		}
	}
	ui.Show(func() bool { return current.Get().text != "" }, func() {
		size := a.c.Size()
		hover := ui.NewSignal(false)
		panel := ui.Row().KeepFocus().OnHover(hover.Set).Style(
			s.Position(s.Absolute), s.Right(16), s.Bottom(statusHeight+10),
			s.Width(func() float32 { return min(356, max(0, size.Get().Width-32)) }),
			s.Padding(10), s.Gap(8), s.Align(s.Start), s.Radius(islandRadius),
			s.Background(side), s.BorderWidth(1), s.BorderColor(border),
			s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(0, 0, 0, 0.18)}))
		panel.Children(func() {
			ui.DynamicOn(func() messageKind { return current.Get().kind }, func(kind messageKind) {
				name, color := "circle-alert", accent
				switch kind {
				case failed:
					color = danger
				case passed:
					name, color = "circle-check", success
				}
				icon(name, 18).Style(s.TextColor(color))
			})
			body := ui.Column().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Overflow(s.Scroll),
				s.MaxHeight(func() float32 { return max(0, size.Get().Height-statusHeight-54) }))
			body.Children(func() {
				ui.Text(func() string { return current.Get().text }).Role(ui.RoleStatus).Style(s.Width(s.Fill), s.NoShrink(true), s.FontSize(13))
			})
			ui.Effect(func() {
				current.Get()
				body.ScrollTo(0, 0)
			})
			label := func() string {
				a.language.Get()
				return a.tr("关闭提示", "Dismiss notification")
			}
			// Replacing the button cancels any pointer or Space press it owns.
			// Enter activates on key-down. Let the window own the rest of
			// the press even if focus moves back to the terminal.
			ui.DynamicOn(current.Get, func(shown *message) {
				ui.ButtonBase().Label(label).Tooltip(label).Style(s.Width(26), s.Height(26), s.NoShrink(true), s.Radius(controlRadius),
					s.TextColor(muted), s.Cursor(s.CursorPointer), s.Hover(s.Background(selected)), s.Focused(s.Background(selected))).
					OnKey(func(e ui.KeyEvent) bool {
						if e.Key == ui.KeyEnter && e.Mods == 0 && !e.Repeat {
							key := enterFor(e.Key, e.Code)
							a.terminalEnter.held |= key
							a.terminalEnter.text = key
						}
						return e.Key == ui.KeyEnter && e.Repeat
					}).
					OnClick(func() { dismiss(shown) }).Children(func() { icon("x", 16) })
			})
		})
		a.feedbackTimer(func() bool {
			return hover.Get() || panel.FocusWithin() || a.modal.Get()
		})
	})
}

func (a *app) feedbackTimer(paused func() bool) {
	// Each replacement owns its countdown. Disposing either effect
	// cancels the window timer before a new one can be scheduled.
	ui.Effect(func() {
		m := a.notice.Get()
		if m.text == "" {
			return
		}
		remaining := 3 * time.Second
		if m.kind == failed {
			remaining = 8 * time.Second
		}
		ui.Effect(func() {
			if paused() {
				return
			}
			start := a.c.Now()
			stop := a.c.After(remaining, func() {
				if !a.closing && a.notice.Peek() == m {
					a.notice.Set(message{})
				}
			})
			ui.OnCleanup(func() {
				stop()
				remaining -= a.c.Now().Sub(start)
			})
		})
	})
}

func (a *app) transferHint() string {
	if n := a.pendingTransfers.Get(); n > 0 {
		return fmt.Sprintf(a.tr("传输页有 %d 项待处理", "%d pending in Transfers"), n)
	}
	return a.tr("传输", "Transfers")
}

func (a *app) transferTool() {
	ui.ButtonBase().Label(a.tr("传输", "Transfers")).Tooltip(a.transferHint).OnClick(a.openTransfers).Style(s.Width(32), s.Height(32), s.NoShrink(true),
		s.Radius(controlRadius), s.Hover(s.Background(selected)), s.Cursor(s.CursorPointer)).Children(func() {
		icon("arrow-up-down", 20)
		ui.Show(func() bool { return a.pendingTransfers.Get() > 0 }, func() {
			ui.Box().Style(s.Position(s.Absolute), s.Right(1), s.Top(1), s.Width(7), s.Height(7), s.Radius(4), s.Background(accent))
		})
	})
}
