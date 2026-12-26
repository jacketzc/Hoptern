package main

import (
	"context"
	"slices"
	"strconv"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

type dialog struct {
	buttonsOnly  bool
	form         bool
	compact      bool
	tabbyProblem *ui.Signal[string]
	restore      *tab
	ctx          context.Context
	build        func()
	cancel       func()
	dismissChild func() bool
}

func (a *app) show(d *dialog) {
	a.dialogs = append(a.dialogs, d)
	if len(a.dialogs) == 1 {
		a.modal.Set(true)
	}
}

func (a *app) finish() {
	a.dialogs[0].cancel = nil
	a.modal.Set(false)
}

func (a *app) dialogHost() {
	a.terminalEnter.modal = a.modal
	ui.Dialog(a.modal, func(panel ui.Element) {
		a.trackDialogPanel(panel)
		d := a.dialogs[0]
		if d.buttonsOnly {
			dialogButtons(panel)
		}
		if d.form {
			width, height := 672, 598
			if d.compact {
				width, height = 608, 440
			}
			panel.Style(s.Width(width), s.Height(height), s.MaxWidth(s.Percent(97)), s.MaxHeight(s.Percent(97)), s.Padding(0), s.Gap(0), s.Radius(10), s.Background(formPanel), s.BorderWidth(1), s.BorderColor(formEdge), s.FontSize(13), s.TextColor(formText)).Children(d.build)
			return
		}
		panel.Style(s.Width(640), s.MaxWidth(s.Percent(96)), s.MaxHeight(s.Percent(95)), s.Padding(16), s.Gap(10), s.Radius(8)).Children(d.build)
	})
	ui.Effect(func() {
		if a.modal.Get() || len(a.dialogs) == 0 {
			return
		}
		if a.writing {
			a.modal.Set(true)
			return
		}
		d := a.dialogs[0]
		a.dialogs[0] = nil
		a.dialogs = a.dialogs[1:]
		if d.tabbyProblem != nil {
			// Both cancellation and successful selection retire pending drop errors.
			a.tabbyDropBatch++
		}
		if d.cancel != nil {
			d.cancel()
		}
		if d.cancel != nil && len(a.dialogs) == 0 {
			if t := d.restore; t != nil && t.term != nil {
				a.post(func() {
					// Preserve the control MyGo restored, including non-text
					// controls. A dismissed menu may leave no focus at all.
					if !a.modal.Peek() && a.current.Peek() == t && !a.c.Root().FocusWithin() {
						t.view.Focus()
					}
				})
			}
		}
		for len(a.dialogs) > 0 {
			next := a.dialogs[0]
			if next.ctx == nil || next.ctx.Err() == nil {
				a.post(func() { a.modal.Set(true) })
				break
			}
			a.dialogs = a.dialogs[1:]
		}
	})
}

func (a *app) actions(fn func()) ui.Element {
	var cancel ui.Element
	dialogButtons(ui.Row()).Style(s.Gap(6), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true)).Children(func() {
		cancel = ui.Button(a.tr("取消", "Cancel")).OnClick(a.cancelForm)
		fn()
	})
	return cancel
}

func (a *app) ask(message, verb string, yes, no func()) *dialog {
	d := &dialog{cancel: no, build: func() {
		ui.Text(message).Style(s.FontSize(14), s.Overflow(s.Scroll), s.Shrink(1))
		a.actions(func() { ui.PrimaryButton(verb).OnClick(func() { a.finish(); yes() }) }).Focus(ui.FocusOptions{FocusVisible: true})
	}}
	a.show(d)
	return d
}

func (a *app) authLabel(key bool) string {
	if key {
		return a.tr("私钥口令（可空）", "Key passphrase (optional)")
	}
	return a.tr("密码", "Password")
}

func field(label string, value *ui.Signal[string], actions ...func()) *ui.TextInputElement {
	var input *ui.TextInputElement
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(label).Style(s.Width(106))
		input = ui.TextInput(value)
		input.Style(s.Width(0), s.MinWidth(0), s.Grow(1), s.Height(32))
		for _, action := range actions {
			action()
		}
	})
	return input
}

func fontSizes() []string {
	var v []string
	for i := 8; i <= 32; i++ {
		v = append(v, strconv.Itoa(i))
	}
	return v
}

func (a *app) preferences() {
	p := a.data.Settings
	a.islands.Set(p.WorkspaceLayout != layoutClassic)
	a.language.Set(p.Language)
	a.applyTransferSettings()
	if a.w != nil {
		a.syncTray()
	}
	a.applyTheme(p.Theme)
	a.c.SetZoom(float32(p.Zoom) / 100)
	for _, t := range a.tabs {
		if t.term != nil {
			a.appearance(t)
		}
	}
	// Keep the mounted context handler in sync with the terminal's
	// right-click action even when preferences change outside Settings.
	bump(a.revision)
}

var themeModes = []string{"system", "light", "dark"}

func (a *app) themeIndex() int { return max(0, slices.Index(themeModes, a.data.Settings.Theme)) }

func (a *app) themeLabels() []string {
	return []string{a.tr("跟随系统", "System"), a.tr("浅色", "Light"), a.tr("深色", "Dark")}
}

func (a *app) applyTheme(mode string) {
	switch mode {
	case "light":
		a.theme.Set(ui.LightTheme().WithAccent(accent))
	case "dark":
		a.theme.Set(ui.DarkTheme().WithAccent(accent))
	default:
		a.theme.Set(nil)
	}
}

func (a *app) pickKey(key *ui.Signal[bool], path *ui.Signal[string], problem *ui.Signal[message]) {
	opts := mygo.OpenDialogOptions{Parent: a.w, Title: a.tr("选择 SSH 私钥", "Select SSH private key"), ShowHiddenFiles: true}
	owner := a.dialogs[0]
	go func() {
		files, err := mygo.Dialog.Open(opts)
		a.post(func() {
			if !a.modal.Peek() || len(a.dialogs) == 0 || a.dialogs[0] != owner || !key.Peek() {
				return
			}
			if err != nil {
				problem.Set(failure(a.tr("无法打开文件选择器，请手动输入路径", "Cannot open file picker. Enter the path manually.")))
				return
			}
			if len(files) == 1 {
				path.Set(files[0])
				problem.Set(message{})
			}
		})
	}()
}

func (a *app) quickDialog() {
	addr, problem := ui.NewSignal(""), ui.NewSignal("")
	a.show(&dialog{restore: a.current.Peek(), cancel: func() { addr.Set("") }, build: func() {
		next := func() {
			p, err := profile.Parse(addr.Peek())
			if err != nil {
				problem.Set(a.tr("地址格式错误", "Invalid SSH address"))
				return
			}
			a.finish()
			a.editor(p)
		}
		ui.Text(a.tr("快速连接", "Quick connect"))
		ui.TextInput(addr).Placeholder("user@host:port").OnSubmit(next).Style(s.Width(s.Fill)).Focus()
		ui.Text(problem).Style(s.TextColor(danger))
		a.actions(func() { ui.PrimaryButton(a.tr("继续", "Continue")).OnClick(next) })
	}})
}

func (a *app) saveTemporary(t *tab) {
	if !t.temporary {
		return
	}
	name := ui.NewSignal(t.p.Name)
	a.show(&dialog{build: func() {
		ui.Text(endpoint(t.p))
		field(a.tr("名称", "Name"), name).Focus()
		a.actions(func() {
			ui.PrimaryButton(a.tr("另存为档案", "Save as profile")).OnClick(func() {
				p := t.p
				p.Name = name.Peek()
				if p.Prepare() != nil || !a.data.ValidJump(p) {
					a.notice.Set(failure(a.tr("跳板已改变，请重新建立连接", "Jump host changed. Open a new connection.")))
					a.finish()
					return
				}
				a.finish()
				if _, exists := a.saved(p.ID); exists {
					return
				}
				a.data = a.data.With(p, false)
				a.selected.Set(p.ID)
				a.save()
			})
		})
	}})
}
