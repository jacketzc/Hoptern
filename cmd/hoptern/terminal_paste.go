package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// All terminal clipboard paths arrive here, including native edit roles.
// Keep the originating terminal even if another shell later owns this tab.
func (a *app) terminalPaste(ctx context.Context, t *tab, term *terminal.Terminal, data transfer.Data) {
	generation, output := t.generation, t.output
	live := func() bool {
		return !a.closing && ctx.Err() == nil && !t.failed.Peek() && a.current.Peek() == t &&
			term != nil && t.term == term && t.generation == generation && t.output == output && slices.Contains(a.tabs, t)
	}
	if !live() || a.modal.Peek() || len(a.dialogs) != 0 {
		return
	}
	raw, err := data.Read(transfer.Text)
	if err != nil || len(raw) == 0 || !live() {
		return
	}
	text := string(raw)
	if !needsPastePreview(text) {
		term.Paste(text)
		return
	}
	target := t.title()
	if t.local == nil {
		target += " · " + endpoint(t.p)
	}
	d := &dialog{ctx: ctx}
	d.build = func() {
		// Cancel as soon as focus moves to a different pane, even if the
		// original pane later becomes current again.
		ui.Watch(func() bool {
			a.current.Get()
			a.revision.Get()
			t.failed.Get()
			return live()
		}, func(valid, _ bool) {
			if !valid {
				a.modal.Set(false)
			}
		})
		stop := context.AfterFunc(ctx, func() {
			a.post(func() {
				if len(a.dialogs) > 0 && a.dialogs[0] == d {
					a.modal.Set(false)
				}
			})
		})
		ui.OnCleanup(func() { stop() })
		a.pasteDialog(fileText(target), text, func(value string) {
			if live() {
				term.Paste(value)
			}
		})
	}
	a.show(d)
}

func (a *app) pasteDialog(target, text string, paste func(string)) {
	p := previewPaste(text)
	trim := ui.NewSignal(false)
	ui.Text(a.tr("粘贴内容可能执行命令", "Pasting may run commands")).Style(s.FontWeight(s.Semibold), s.FontSize(15))
	ui.Text(a.tr("目标 · ", "Target · ") + target).Tooltip(target).Style(s.SingleLine(true))
	trailing := a.tr("无", "No")
	if p.trailing {
		trailing = a.tr("有", "Yes")
	}
	metadata := a.tr("%d 行 · 末尾换行 · %s", "%d lines · Trailing newline · %s")
	if p.lines == 1 {
		metadata = a.tr("%d 行 · 末尾换行 · %s", "%d line · Trailing newline · %s")
	}
	ui.Text(fmt.Sprintf(metadata, p.lines, trailing))
	ui.Column().Focusable().Label(a.tr("粘贴预览", "Paste preview")).Style(
		s.Width(s.Fill), s.Height(178), s.Shrink(1), s.MinHeight(0), s.Overflow(s.Scroll),
		s.Padding(8), s.Radius(5), s.BorderWidth(1), s.BorderColor(formEdge), s.Background(formInput),
	).Children(func() {
		ui.Text(p.body).Style(s.Font("monospace"), s.FontSize(13), s.FixedLineHeight(20), s.TextColor(formText), s.NoWrap(true), s.NoShrink(true), s.AlignSelf(s.Start))
	})
	if p.omitted {
		ui.Text(a.tr("预览已省略部分内容，确认后仍将粘贴完整内容。", "Preview truncated. Confirming pastes the full content.")).Style(s.TextColor(danger))
	}
	ui.Checkbox(trim, a.tr("去除末尾换行", "Remove trailing newlines")).Disabled(!p.trailing)
	a.actions(func() {
		ui.PrimaryButton(a.tr("粘贴", "Paste")).OnClick(func() {
			a.finish()
			paste(pastePayload(text, trim.Peek()))
		})
	}).Focus(ui.FocusOptions{FocusVisible: true})
}
