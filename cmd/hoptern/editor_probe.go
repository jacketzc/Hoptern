package main

import (
	"context"
	"errors"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// All ownership and signal changes are made on the UI thread. A cancelled
// request can still have both a prompt and a completion in the post queue.
type editorProbe struct {
	a       *app
	owner   *dialog
	problem *ui.Signal[message]
	busy    *ui.Signal[bool]
	child   *ui.Signal[*dialog]
}

type probeRequest struct {
	*editorProbe
	cancel context.CancelFunc
}

func newEditorProbe(a *app, owner *dialog, problem *ui.Signal[message]) *editorProbe {
	return &editorProbe{a, owner, problem, ui.NewSignal(false), ui.NewSignal[*dialog](nil)}
}

func (p *editorProbe) visible() bool {
	a := p.a
	return !a.closing && a.modal.Peek() && len(a.dialogs) != 0 && a.dialogs[0] == p.owner
}

func (r *probeRequest) active() bool {
	return r.a.testing == r && r.visible()
}

func (p *editorProbe) mount() {
	ui.DialogFor(p.child, func(d *dialog, panel ui.Element) {
		p.a.trackDialogPanel(panel)
		panel.Style(s.Width(576), s.MaxWidth(s.Percent(96)), s.MaxHeight(s.Percent(95)), s.Padding(16), s.Gap(10), s.Radius(8))
		d.build()
	})
	// DialogFor clears its item on Escape and backdrop dismissal. A normal
	// answer disarms cancel before clearing the item.
	ui.Watch(p.child.Get, func(next, prev *dialog) {
		if prev != nil && prev.cancel != nil {
			prev.cancel()
		}
	})
}

func (p *editorProbe) reset() {
	if r := p.a.testing; r != nil && r.editorProbe == p {
		p.a.testing = nil
		r.cancel()
		p.child.Set(nil)
		p.busy.Set(false)
	}
	p.problem.Set(message{})
}

func (p *editorProbe) stop() {
	p.reset()
	p.problem.Set(message{text: p.a.tr("测试已取消", "Test cancelled")})
}

func (p *editorProbe) start(q profile.Profile, input string) {
	a := p.a
	if a.testing != nil || !p.visible() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &probeRequest{p, cancel}
	a.testing = r
	p.busy.Set(true)
	p.problem.Set(message{text: a.tr("正在测试…", "Testing…")})
	t := a.destination(q)
	prompts := authFlow{a: a, probe: r}.prompts(a.allData(), q, input)
	a.jobs.Go(func() {
		err := a.ssh.Test(ctx, t, prompts)
		cancel()
		a.post(func() { r.complete(err) })
	})
}

func (r *probeRequest) complete(err error) {
	if !r.active() {
		return
	}
	if errors.Is(err, context.Canceled) {
		r.stop()
		return
	}
	r.reset()
	if err != nil {
		r.problem.Set(failure(r.a.tr("测试失败", "Test failed") + " · " + err.Error()))
	} else {
		r.problem.Set(message{r.a.tr("测试成功", "Connection test succeeded"), passed})
	}
}

func (p *editorProbe) controls(start func()) {
	ui.Button(func() string {
		if p.busy.Get() {
			return p.a.tr("停止测试", "Stop test")
		}
		return p.a.tr("测试连接", "Test")
	}).KeepFocus().Style(s.Height(32), s.Width(96), s.Radius(5), s.NoShrink(true)).OnClick(func() {
		if p.busy.Peek() {
			p.stop()
		} else {
			start()
		}
	})
	// Center only the spare height so overflowing text starts at the top.
	result := ui.Column().Style(s.Width(0), s.MinWidth(80), s.Grow(1), s.Height(32), s.Justify(s.Center), s.Overflow(s.Scroll))
	result.Tooltip(func() string {
		return p.problem.Get().text
	}).Children(func() {
		messageText(p.problem).Style(s.Width(s.Fill), s.FontSize(12), s.NoShrink(true))
	})
	ui.Watch(p.problem.Get, func(_, _ message) { result.ScrollTo(0, 0) })
}
