package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	formPanel     = pair("#FFFFFF", "#20242B")
	formInput     = pair("#FFFFFF", "#191D23")
	formEdge      = pair("#CED5DF", "#39404B")
	formRule      = pair("#E2E7EE", "#323943")
	formText      = pair("#253346", "#E3E8F0")
	formHint      = pair("#59697C", "#A2AEBE")
	formActive    = pair("#2A609B", "#96BDF2")
	formPrimary   = pair("#35669F", "#80AFEB")
	formOnPrimary = pair("#FFFFFF", "#101D2F")
)

type messageKind uint8

const (
	info messageKind = iota
	failed
	passed
)

type message struct {
	text string
	kind messageKind
}

func failure(text string) message { return message{text, failed} }

func messageText(v *ui.Signal[message]) ui.Element {
	return ui.Text(func() string { return v.Get().text }).Style(s.TextColor(func() s.Color {
		switch v.Get().kind {
		case passed:
			return success
		case failed:
			return danger
		}
		return muted
	}))
}

func formInset() func() float32 {
	size := ui.Current().Size()
	return func() float32 {
		if size.Get().Width < 600 {
			return 12
		}
		return 24
	}
}

func formRuleLine() {
	ui.Box().Style(s.Height(1), s.NoShrink(true), s.Width(s.Fill), s.Background(formRule))
}

func (a *app) formHeader(title, symbol string, page *ui.Signal[int], labels ...string) ui.Element {
	inset := formInset()
	size := a.c.Size()
	ui.Row().Style(s.Height(func() float32 {
		if size.Get().Height < 470 {
			return 36
		}
		return 52
	}), s.NoShrink(true), s.PaddingX(inset), s.Align(s.Center), s.Gap(10)).Children(func() {
		icon(symbol, 18).Style(s.TextColor(formActive))
		ui.Text(title).Tooltip(title).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		closeLabel := a.tr("关闭", "Close")
		ui.ButtonBase().Label(closeLabel).Tooltip(closeLabel).Style(s.Width(28), s.Height(28), s.Justify(s.Center), s.Align(s.Center), s.Radius(5), s.TextColor(formHint), s.Hover(s.Background(selected))).OnClick(a.cancelForm).Children(func() { icon("x", 16) })
	})
	tabs := ui.Tabs(page, labels...)
	tabs.Style(s.Height(37), s.Gap(func() float32 {
		if size.Get().Width < 540 {
			return 0
		}
		return 18
	}), s.PaddingX(func() float32 { return inset() - 6 }), s.Overflow(s.Scroll))
	for i := range labels {
		tabs.Choice(i).Style(s.Height(37), s.Padding(0, 6), s.TextColor(formHint), s.Checked(s.TextColor(formActive)), s.Hover(s.TextColor(formText)))
	}
	formRuleLine()
	// The header close button precedes the tabs. Never let it become the
	// default Enter action when opening a page without a focused field.
	tabs.Choice(page.Peek()).Focus()
	return tabs.Element
}

func (a *app) cancelForm() {
	if !a.writing {
		a.modal.Set(false)
	}
}

func formPages(page *ui.Signal[int], body func(int)) {
	inset := formInset()
	ui.DynamicOn(page.Get, func(n int) {
		ui.Column().Role(ui.RoleTabPanel).Style(s.Gap(10), s.PaddingY(20), s.PaddingX(inset), s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Height(0), s.Overflow(s.Scroll)).Children(func() { body(n) })
	})
}

func formRow(label string, body func()) {
	size := ui.Current().Size()
	narrow := func() bool { return size.Get().Width < 490 }
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Direction(func() s.Axis {
		if narrow() {
			return s.Vertical
		}
		return s.Horizontal
	}), s.Align(s.Center), s.Gap(func() float32 {
		if narrow() {
			return 4
		}
		return 12
	})).Children(func() {
		if label != "" {
			ui.Text(label).Style(s.AlignSelf(func() s.Alignment {
				if narrow() {
					return s.Start
				}
				return s.Center
			}), s.Width(94), s.NoShrink(true))
		} else {
			ui.Box().Style(s.Width(94), s.Height(0))
		}
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.AlignSelf(s.Stretch), s.Align(s.Center), s.Gap(8)).Children(body)
	})
}

func formControl() s.Attr {
	return s.Of(s.Height(32), s.Radius(5), s.BorderWidth(1), s.BorderColor(formEdge), s.Background(formInput), s.TextColor(formText), s.Focused(s.BorderColor(formActive)))
}

func formField(label string, value *ui.Signal[string], extras ...func()) *ui.TextInputElement {
	var input *ui.TextInputElement
	formRow(label, func() {
		input = ui.TextInput(value)
		input.Label(label).Style(formControl(), s.Width(0), s.MinWidth(0), s.Grow(1))
		for _, f := range extras {
			f()
		}
	})
	return input
}

func formButton[V ui.StringValue](label V, click func()) ui.Element {
	return ui.Button(label).Style(s.Height(32), s.Radius(5), s.Padding(0, 12), s.BorderColor(formEdge), s.Background(bar), s.Hover(s.Background(selected)), s.TextColor(formText), s.NoShrink(true)).OnClick(click)
}

func formFooter(body func()) {
	inset := formInset()
	size := ui.Current().Size()
	formRuleLine()
	dialogButtons(ui.Row()).Style(s.Width(s.Fill), s.Wrap(true), s.PaddingX(inset), s.PaddingY(func() float32 {
		if size.Get().Height < 470 || size.Get().Width < 680 {
			return 5
		}
		return 16
	}), s.NoShrink(true), s.Align(s.Center), s.Justify(s.End), s.Gap(7)).Children(body)
}

func (a *app) cancelButton() {
	formButton(a.tr("取消", "Cancel"), a.cancelForm).Style(s.Background(s.Transparent), s.BorderWidth(0))
}

func primaryAction(label string) ui.Element {
	return ui.PrimaryButton(label).Style(s.Height(32), s.Radius(5), s.Padding(0, 13), s.NoShrink(true), s.Background(formPrimary), s.TextColor(formOnPrimary), s.FontWeight(s.Semibold), s.Hover(s.Opacity(0.9)))
}

// A fixed viewport keeps long errors inside the footer even at maximum zoom.
func formMessage(problem *ui.Signal[message]) {
	size := ui.Current().Size()
	ui.Column().Style(s.Grow(1), s.MinWidth(func() float32 {
		if size.Get().Width < 500 {
			return 136
		}
		return 54
	}), s.NoShrink(true), s.Height(32), s.Overflow(s.Scroll)).Tooltip(func() string { return problem.Get().text }).Children(func() {
		messageText(problem).Style(s.Width(s.Fill), s.FontSize(12), s.NoShrink(true))
	})
}
