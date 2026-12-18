package main

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

type dialog struct {
	restore *tab
	ctx     context.Context
	build   func()
	cancel  func()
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
	ui.Dialog(a.modal, func(panel ui.Element) {
		d := a.dialogs[0]
		panel.Style(s.Width(640), s.MaxWidth(s.Percent(96)), s.MaxHeight(s.Percent(95)), s.Padding(16), s.Gap(10), s.Radius(8)).Children(d.build)
	})
	ui.Effect(func() {
		if a.modal.Get() || len(a.dialogs) == 0 {
			return
		}
		d := a.dialogs[0]
		a.dialogs[0] = nil
		a.dialogs = a.dialogs[1:]
		if d.cancel != nil {
			d.cancel()
		}
		if d.cancel != nil && len(a.dialogs) == 0 {
			if t := d.restore; t != nil && t.term != nil {
				a.post(func() {
					if !a.modal.Peek() && a.current.Peek() == t {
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

func (a *app) actions(fn func()) {
	ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true)).Children(func() {
		ui.Button(a.tr("取消", "Cancel")).OnClick(func() { a.modal.Set(false) })
		fn()
	})
}

func (a *app) ask(message, verb string, yes, no func()) *dialog {
	d := &dialog{cancel: no, build: func() {
		ui.Text(message).Style(s.FontSize(14), s.Overflow(s.Scroll), s.Shrink(1))
		a.actions(func() { ui.PrimaryButton(verb).OnClick(func() { a.finish(); yes() }) })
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

func (a *app) authenticate(p profile.Profile, old *tab) {
	secret := ui.NewSignal("")
	a.show(&dialog{cancel: func() { secret.Set("") }, build: func() {
		submit := func() { v := secret.Peek(); secret.Set(""); a.finish(); a.connect(p, v, old) }
		ui.Text(p.User + "@" + p.Host + " · " + strconv.Itoa(p.Port)).Style(s.FontWeight(s.Bold))
		ui.Text(a.authLabel(p.KeyPath != ""))
		ui.TextInput(secret).Password(true).OnSubmit(submit).Style(s.Width(s.Fill)).Focus()
		a.actions(func() { ui.PrimaryButton(a.tr("连接", "Connect")).OnClick(submit) })
	}})
}

func groupNames(profiles []profile.Profile) []string {
	seen := make(map[string]bool)
	var names []string
	for _, p := range profiles {
		prefix := ""
		for _, part := range strings.Split(p.Group, "/") {
			if part == "" {
				continue
			}
			if prefix != "" {
				prefix += "/"
			}
			prefix += part
			if !seen[prefix] {
				names = append(names, prefix)
				seen[prefix] = true
			}
		}
	}
	slices.Sort(names)
	return names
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

func (a *app) editor(p profile.Profile) {
	if p.Port == 0 {
		p.Port = 22
	}
	name, group, host, port, user, path, secret := ui.NewSignal(p.Name), ui.NewSignal(p.Group), ui.NewSignal(p.Host), ui.NewSignal(strconv.Itoa(p.Port)), ui.NewSignal(p.User), ui.NewSignal(p.KeyPath), ui.NewSignal("")
	key := ui.NewSignal(p.KeyPath != "")
	problem := ui.NewSignal("")
	a.show(&dialog{restore: a.current.Peek(), cancel: func() { secret.Set("") }, build: func() {
		submit := func(save, connect bool) {
			q := profile.Profile{ID: p.ID, Name: name.Peek(), Group: strings.Trim(group.Peek(), " /"), User: user.Peek(), Host: host.Peek()}
			q.Port, _ = strconv.Atoi(port.Peek())
			if key.Peek() {
				q.KeyPath = strings.TrimSpace(path.Peek())
			}
			if q.Prepare() != nil || key.Peek() && q.KeyPath == "" {
				problem.Set(a.tr("请检查主机、端口、用户和密钥绝对路径", "Check host, port, user and absolute key path"))
				return
			}
			v := secret.Peek()
			secret.Set("")
			a.finish()
			if save {
				a.data = a.data.With(q, false)
				a.selected.Set(q.ID)
				a.save()
			}
			if connect {
				a.connect(q, v, nil)
			}
		}
		ui.Text(a.tr("SSH 连接", "SSH connection")).Style(s.FontSize(16), s.FontWeight(s.Bold))
		ui.Column().Style(s.Gap(8), s.Overflow(s.Scroll), s.Shrink(1), s.Width(s.Fill)).Children(func() {
			field(a.tr("名称", "Name"), name)
			field(a.tr("分组", "Group"), group, func() {
				if names := groupNames(a.data.Profiles); len(names) > 0 {
					ui.Button(a.tr("已有分组", "Groups")).PopoverMenuButton(func(m *ui.Menu) {
						m.Item(a.tr("不分组", "Ungrouped")).OnClick(func() { group.Set("") })
						for _, name := range names {
							m.Item(name).OnClick(func() { group.Set(name) })
						}
					})
				}
			}).Placeholder(a.tr("输入新分组，如 工作/开发", "New group, e.g. Work/Dev"))
			h := field(a.tr("主机", "Host"), host)
			field(a.tr("端口", "Port"), port)
			u := field(a.tr("用户", "User"), user)
			ui.Effect(func() { key.Get(); secret.Set("") })
			ui.Switch(key, a.tr("使用私钥", "Use private key"))
			ui.Show(key, func() {
				field(a.tr("私钥路径", "Key path"), path, func() {
					ui.Button(a.tr("浏览…", "Browse…")).OnClick(func() {
						a.pickKey(key, path, problem)
					})
				})
			})
			ui.DynamicOn(key.Get, func(useKey bool) {
				input := field(a.authLabel(useKey), secret).Password(true).OnSubmit(func() { submit(p.ID != "", true) })
				if host.Peek() != "" && user.Peek() != "" {
					input.Focus()
				}
			})
			if host.Peek() == "" {
				h.Focus()
			} else if user.Peek() == "" {
				u.Focus()
			}
			ui.Text(a.tr("密码和口令仅用于本次认证", "Secrets are used for this sign-in only.")).Style(s.FontSize(12))
			ui.Text(problem).Style(s.TextColor(danger))
		})
		a.actions(func() {
			ui.Button(a.tr("保存", "Save")).OnClick(func() { submit(true, false) })
			if p.ID == "" {
				ui.Button(a.tr("仅连接", "Connect once")).OnClick(func() { submit(false, true) })
			}
			ui.PrimaryButton(a.tr("保存并连接", "Save & connect")).OnClick(func() { submit(true, true) })
		})
	}})
}

func (a *app) settings() {
	pref := a.data.Settings
	shell, dir := ui.NewSignal(pref.LocalShell), ui.NewSignal(pref.LocalDir)
	lang := ui.NewSignal(map[bool]string{true: "中文", false: "English"}[pref.Language == "zh"])
	themes := a.themeLabels()
	theme := ui.NewSignal(themes[a.themeIndex()])
	zoom := ui.NewSignal(strconv.Itoa(pref.Zoom))
	points := ui.NewSignal(strconv.Itoa(pref.Points))
	a.show(&dialog{build: func() {
		ui.Text(a.tr("设置", "Settings")).Style(s.FontWeight(s.Bold))
		ui.Column().Style(s.Gap(8), s.Overflow(s.Scroll), s.Shrink(1)).Children(func() {
			field(a.tr("本地 Shell", "Local shell"), shell).Placeholder(a.tr("默认或绝对路径", "Default or absolute path"))
			field(a.tr("初始目录", "Start in"), dir).Placeholder(a.tr("主目录", "Home directory"))
			for _, item := range []struct {
				label   string
				v       *ui.Signal[string]
				options []string
			}{
				{"语言 · Language", lang, []string{"中文", "English"}},
				{a.tr("界面主题", "Theme"), theme, themes},
				{a.tr("界面缩放 %", "UI zoom %"), zoom, []string{"75", "90", "100", "110", "125", "150", "175", "200"}},
				{a.tr("终端字号 pt", "Terminal pt"), points, fontSizes()},
			} {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() { ui.Text(item.label).Style(s.Width(140)); ui.Select(item.v, item.options).Style(s.Width(160)) })
			}
		})
		a.actions(func() {
			ui.PrimaryButton(a.tr("应用", "Apply")).OnClick(func() {
				a.finish()
				pref.LocalShell, pref.LocalDir = shell.Peek(), dir.Peek()
				pref.Language = map[string]string{"中文": "zh", "English": "en"}[lang.Peek()]
				pref.Theme = themeModes[max(0, slices.Index(themes, theme.Peek()))]
				pref.Zoom, _ = strconv.Atoi(zoom.Peek())
				pref.Points, _ = strconv.Atoi(points.Peek())
				for _, t := range a.tabs {
					if pref.Points != a.data.Settings.Points {
						t.points = pref.Points
					}
				}
				a.data.Settings = pref
				a.preferences()
				a.save()
			})
		})
	}})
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
	a.language.Set(p.Language)
	a.applyTheme(p.Theme)
	a.c.SetZoom(float32(p.Zoom) / 100)
	for _, t := range a.tabs {
		if t.term != nil {
			t.term.SetFont(a.font(t.points))
		}
	}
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

func (a *app) pickKey(key *ui.Signal[bool], path, problem *ui.Signal[string]) {
	opts := mygo.OpenDialogOptions{Parent: a.w, Title: a.tr("选择 SSH 私钥", "Select SSH private key"), ShowHiddenFiles: true}
	owner := a.dialogs[0]
	go func() {
		files, err := mygo.Dialog.Open(opts)
		a.post(func() {
			if !a.modal.Peek() || len(a.dialogs) == 0 || a.dialogs[0] != owner || !key.Peek() {
				return
			}
			if err != nil {
				problem.Set(a.tr("无法打开文件选择器，请手动输入路径", "Cannot open file picker. Enter the path manually."))
				return
			}
			if len(files) == 1 {
				path.Set(files[0])
				problem.Set("")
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
	name := ui.NewSignal(t.p.Name)
	a.show(&dialog{build: func() {
		ui.Text(endpoint(t.p))
		field(a.tr("名称", "Name"), name).Focus()
		a.actions(func() {
			ui.PrimaryButton(a.tr("另存为档案", "Save as profile")).OnClick(func() {
				p := t.p
				p.Name = name.Peek()
				if p.Prepare() != nil {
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
