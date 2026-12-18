package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

var algorithmNames = []string{"KEX", "Cipher", "MAC", "Host Key", "Public Key Authentication"}

type algorithmForm struct {
	values    *ui.Signal[[5]string]
	legacy    *ui.Signal[bool]
	inherited [5]string
}

func algorithms(v [5]string, legacy bool) *algorithmForm {
	return &algorithmForm{ui.NewSignal(v), ui.NewSignal(legacy), [5]string{}}
}

func (a *app) algorithmEditor(f *algorithmForm, global bool) {
	group := ui.NewSignal(algorithmNames[0])
	ui.Text(a.tr("修改仅影响新连接，现有会话需重连", "Reconnect to apply changes to existing sessions."))
	ui.Select(group, algorithmNames).Style(s.Width(s.Fill))
	if !global {
		ui.Switch(f.legacy, a.tr("仅本档案显示并允许选择遗留算法（安全性较低）", "Allow legacy choices for this profile only (less secure)"))
	}
	ui.Dynamic(func() {
		i := max(0, slices.Index(algorithmNames, group.Get()))
		raw := f.values.Get()
		set := func(value string) { v := f.values.Peek(); v[i] = value; f.values.Set(v) }
		available := remote.Options(!global && f.legacy.Get())[i]
		current := raw[i]
		if current == "" {
			label := a.tr("继承", "Inherited")
			if global {
				label = a.tr("安全默认", "Secure defaults")
			}
			ui.Text(label)
			current = f.inherited[i]
			if current == "" {
				current = strings.Join(remote.Options(false)[i], ",")
			}
		}
		enabled := strings.Split(current, ",")
		if current == "-" {
			enabled = nil
			ui.Text(a.tr("至少选择一种算法", "Select at least one algorithm")).Style(s.TextColor(danger))
		}
		ui.Button(a.tr("还原默认 / 继承", "Restore defaults / inherit")).OnClick(func() { set("") })
		update := func(list []string) {
			if len(list) == 0 {
				set("-")
			} else {
				set(strings.Join(list, ","))
			}
		}
		list := slices.Clone(enabled)
		for _, v := range available {
			if !slices.Contains(enabled, v) {
				list = append(list, v)
			}
		}
		for k, name := range list {
			on := k < len(enabled)
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
				symbol := "☐"
				if on {
					symbol = "☑"
				}
				ui.Button(symbol + " " + name).Style(s.Grow(1)).OnClick(func() {
					v := slices.Clone(enabled)
					if on {
						v = slices.Delete(v, k, k+1)
					} else {
						v = append(v, name)
					}
					update(v)
				})
				swap := func(j int) { v := slices.Clone(enabled); v[j], v[k] = v[k], v[j]; update(v) }
				if on && k > 0 {
					ui.Button("↑").OnClick(func() { swap(k - 1) })
				}
				if on && k+1 < len(enabled) {
					ui.Button("↓").OnClick(func() { swap(k + 1) })
				}
			})
		}
	})
}

func number(n int) *ui.Signal[string] { return ui.NewSignal(strconv.Itoa(n)) }

func parseNumber(v *ui.Signal[string], max int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v.Peek()))
	if err != nil || n < 0 || n > max {
		return -1
	}
	return n
}

func (a *app) editor(p profile.Profile) {
	if p.Port == 0 {
		p.Port = 22
	}
	name, group, host, port, user, path, secret := ui.NewSignal(p.Name), ui.NewSignal(p.Group), ui.NewSignal(p.Host), number(p.Port), ui.NewSignal(p.User), ui.NewSignal(p.KeyPath), ui.NewSignal("")
	auth := ui.NewSignal(p.Method())
	fingerprint := ui.NewSignal(p.AgentFingerprint)
	agentIDs := ui.NewSignal("")
	viaJump := ui.NewSignal(p.JumpID != "")
	jump := ui.NewSignal(p.JumpID)
	timeout, keepalive := optionalNumber(p.Timeout), optionalNumber(p.Keepalive)
	problem := ui.NewSignal(message{})
	remember, forget := ui.NewSignal(false), ui.NewSignal(false)
	alg := algorithms(p.Algorithms, p.Legacy)
	alg.inherited = a.data.Settings.Algorithms
	term := terminalForm(p.Terminal)
	page := ui.NewSignal(0)
	d := &dialog{form: true, restore: a.current.Peek(), cancel: func() { secret.Set("") }}
	d.build = func() {
		ui.Effect(func() {
			host.Get()
			port.Get()
			user.Get()
			path.Get()
			auth.Get()
			viaJump.Get()
			jump.Get()
			secret.Set("")
			remember.Set(false)
		})
		// A probe reopens this dialog with the same draft. Only a subsequent
		// edit invalidates the result, not rebuilding controls or changing tabs.
		mounted := false
		ui.Effect(func() {
			host.Get()
			port.Get()
			user.Get()
			path.Get()
			auth.Get()
			fingerprint.Get()
			viaJump.Get()
			jump.Get()
			timeout.Get()
			keepalive.Get()
			alg.values.Get()
			alg.legacy.Get()
			secret.Get()
			forget.Get()
			if mounted && !a.writing {
				problem.Set(message{})
			}
			mounted = true
		})
		submit := func(save, connect, test bool) {
			if a.writing {
				return
			}
			if p.ID != "" {
				if current, ok := a.saved(p.ID); !ok || current != p {
					problem.Set(failure(a.tr("档案已改变，请重新打开", "Profile changed. Reopen the editor.")))
					return
				}
			}
			q := p
			q.Name, q.Group, q.Host, q.Port, q.User = name.Peek(), strings.Trim(group.Peek(), " /"), host.Peek(), parseNumber(port, 65535), user.Peek()
			q.Auth, q.KeyPath, q.AgentFingerprint = auth.Peek(), "", ""
			if q.Auth == "key" {
				q.KeyPath = strings.TrimSpace(path.Peek())
			}
			if q.Auth == "agent" {
				q.AgentFingerprint = strings.TrimSpace(fingerprint.Peek())
			}
			q.JumpID = ""
			if viaJump.Peek() {
				q.JumpID = jump.Peek()
				if q.JumpID == "" {
					problem.Set(failure(a.tr("请选择跳板档案或改用直连", "Choose a jump host or switch to Direct")))
					return
				}
			}
			q.Timeout, q.Keepalive = optionalValue(timeout, 86400), optionalValue(keepalive, 86400)
			q.Algorithms, q.Legacy = alg.values.Peek(), alg.legacy.Peek()
			var ok bool
			q.Terminal, ok = term.read()
			if q.Prepare() != nil || !ok || strings.Contains(q.Group, "//") || !a.data.ValidJump(q) {
				problem.Set(failure(a.tr("请检查地址、用户、密钥路径、分组、跳板与终端参数", "Check address, user, key path, group, jump and terminal settings")))
				return
			}
			data := a.data
			if forget.Peek() || q.Binding != data.Binding(q) {
				data = retire(data, q)
				q.CredentialRef = ""
				q.Binding = ""
			}
			if err := remote.Validate(destination(data, q)); err != nil {
				problem.Set(failure(err.Error()))
				return
			}
			input := secret.Peek()
			if test {
				if a.testing != nil {
					problem.Set(message{text: a.tr("已有测试进行中", "A test is already running")})
					return
				}
				secret.Set("")
				a.finish()
				a.testProfile(q, input, func(msg message) { problem.Set(msg); a.show(d) })
				return
			}
			finish := func(saved profile.Profile) {
				secret.Set("")
				a.finish()
				if save {
					a.selected.Set(saved.ID)
				}
				if connect {
					a.connect(saved, input, nil)
				}
			}
			if save {
				data = data.With(q, false).Reconcile()
				if remember.Peek() && (q.Auth == "password" || q.Auth == "key") {
					if input == "" {
						problem.Set(failure(a.tr("请输入要保存的秘密", "Enter a value to save")))
						return
					}
					a.remember(data, q, input, problem, func(saved profile.Profile) { input = ""; finish(saved) })
					return
				}
				a.data = data
				a.save()
			}
			finish(q)
		}
		title := a.tr("新建 SSH 连接", "New SSH connection")
		if p.ID != "" {
			title = a.tr("编辑 SSH 连接", "Edit SSH connection") + " · " + p.Name
		}
		a.formHeader(title, "server", page, a.tr("基本", "Basic"), a.tr("高级", "Advanced"), a.tr("算法", "Algorithms"), a.tr("终端", "Terminal"))
		formPages(page, func(n int) {
			switch n {
			case 1:
				a.timers(timeout, keepalive, false)
			case 2:
				a.algorithmEditor(alg, false)
			case 3:
				a.terminalEditor(term, nil)
			default:
				formField(a.tr("名称", "Name"), name)
				formField(a.tr("分组", "Group"), group, func() {
					ui.ButtonBase().Label(a.tr("已有分组", "Groups")).Style(formControl(), s.Width(32), s.Align(s.Center), s.Justify(s.Center)).PopoverMenuButton(func(m *ui.Menu) {
						m.Item(a.tr("不分组", "Ungrouped")).OnClick(func() { group.Set("") })
						for _, g := range a.data.Groups {
							m.Item(g.Path).OnClick(func() { group.Set(g.Path) })
						}
					}).Children(func() { icon("chevron-down", 16) })
				}).Placeholder(a.tr("输入或选择分组", "Enter or choose group"))
				h := formField(a.tr("主机", "Host"), host, func() {
					ui.Text(a.tr("端口", "Port")).Style(s.MarginLeft(6), s.NoShrink(true))
					ui.TextInput(port).Label(a.tr("端口", "Port")).Style(formControl(), s.Width(88), s.NoShrink(true))
				})
				u := formField(a.tr("用户名", "Username"), user)
				a.routeField(p.ID, viaJump, jump, host)
				formRuleLine()
				formRow(a.tr("认证方式", "Authentication"), func() {
					ui.SelectNamed(auth, []string{"password", "key", "agent", "interactive"}, func(v string) string {
						switch v {
						case "password":
							return a.tr("密码", "Password")
						case "key":
							return a.tr("私钥", "Private key")
						case "agent":
							return "SSH Agent"
						default:
							return a.tr("交互式认证", "Keyboard interactive")
						}
					}).Style(formControl(), s.Width(s.Fill))
				})
				ui.DynamicOn(auth.Get, func(method string) {
					key := ui.NewSignal(method == "key")
					switch method {
					case "agent":
						formField(a.tr("指纹", "Fingerprint"), fingerprint, func() {
							formButton(a.tr("读取身份", "List keys"), func() {
								a.jobs.Go(func() {
									ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
									defer cancel()
									ids, err := remote.AgentIdentities(ctx)
									a.post(func() {
										if len(a.dialogs) == 0 || a.dialogs[0] != d || auth.Peek() != "agent" {
											return
										}
										if err != nil || len(ids) == 0 {
											problem.Set(failure(a.tr("Agent 不可用或无身份", "Agent unavailable or empty")))
											return
										}
										problem.Set(message{text: fmt.Sprintf(a.tr("已读取 %d 个身份", "%d SSH Agent identities"), len(ids))})
										// Discovery is read-only. Only an explicit choice changes the fingerprint.
										agentIDs.Set(strings.Join(ids, ","))
									})
								})
							})
						})
						ui.Dynamic(func() {
							for _, id := range strings.Split(agentIDs.Get(), ",") {
								if id != "" {
									formRow("", func() { ui.Button(id).Tooltip(id).OnClick(func() { fingerprint.Set(id) }) })
								}
							}
						})
					case "interactive":
						formRow("", func() {
							ui.Text(a.tr("连接时按提示完成认证", "Respond to prompts when connecting.")).Style(s.TextColor(formHint))
						})
					default:
						if key.Peek() {
							formField(a.tr("私钥路径", "Key path"), path, func() { formButton(a.tr("浏览…", "Browse…"), func() { a.pickKey(key, path, problem) }) })
						}
						label, saveLabel, placeholder := a.tr("密码", "Password"), a.tr("保存时记住密码", "Remember password on save"), a.tr("输入密码", "Enter password")
						if key.Peek() {
							label, saveLabel, placeholder = a.tr("私钥口令", "Passphrase"), a.tr("保存时记住口令", "Remember passphrase on save"), a.tr("可选", "Optional")
						}
						input := formField(label, secret).Placeholder(placeholder).Password(true).OnSubmit(func() { submit(p.ID != "", true, false) })
						if host.Peek() != "" && user.Peek() != "" {
							input.Focus()
						}
						formRow("", func() {
							ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true), s.Width(s.Fill)).Children(func() {
								ui.Checkbox(remember, saveLabel)
								ui.Text(a.tr("存入系统密钥环", "System keyring")).Style(s.TextColor(formHint), s.FontSize(12))
							})
						})
					}
				})
				if p.CredentialRef != "" {
					formRow("", func() { ui.Checkbox(forget, a.tr("已保存 · 保存时清除", "Saved · clear on save")) })
				}
				if host.Peek() == "" {
					h.Focus()
				} else if user.Peek() == "" {
					u.Focus()
				}
			}
		})
		formFooter(func() {
			formButton(a.tr("测试连接", "Test"), func() { submit(false, false, true) })
			messageText(problem).Tooltip(func() string { return problem.Get().text }).Style(s.Grow(1), s.Width(54), s.MinWidth(54), s.FontSize(12), s.MaxHeight(32), s.Overflow(s.Scroll))
			a.cancelButton()
			if p.ID == "" {
				formButton(a.tr("仅连接", "Connect once"), func() { submit(false, true, false) })
			}
			formButton(a.tr("保存", "Save"), func() { submit(true, false, false) })
			primaryAction(a.tr("保存并连接", "Save & connect")).OnClick(func() { submit(true, true, false) })
		})
	}
	a.show(d)
}

func (a *app) routeField(id string, viaJump *ui.Signal[bool], jump, host *ui.Signal[string]) {
	formRow(a.tr("连接方式", "Connection"), func() {
		ui.RadioGroup(func() {
			ui.Radio(viaJump, false, a.tr("直连", "Direct"))
			ui.Radio(viaJump, true, a.tr("通过跳板机", "Jump host"))
		}).Style(s.Direction(s.Horizontal), s.Gap(16), s.Wrap(true))
	})
	ui.Show(viaJump, func() {
		formRow(a.tr("跳板机", "Jump host"), func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				summary := func() string {
					if j, ok := a.saved(jump.Get()); ok {
						return j.Name + " · " + endpoint(j) + " → " + host.Get()
					}
					return a.tr("选择跳板", "Select jump host")
				}
				ui.ButtonBase().Style(formControl(), s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.PaddingX(11), s.Gap(6)).Tooltip(summary).PopoverMenuButton(func(m *ui.Menu) {
					choices := 0
					for _, j := range a.data.Profiles {
						if j.ID == id || j.JumpID != "" {
							continue
						}
						choices++
						m.Item(j.Name + " · " + endpoint(j)).Radio(jump.Peek() == j.ID).OnClick(func() { jump.Set(j.ID) })
					}
					if choices == 0 {
						m.Item(a.tr("请先保存一个直连档案", "Save a direct profile first")).Disabled(true)
					}
				}).Children(func() {
					ui.Text(summary).Style(s.SingleLine(true), s.MinWidth(0), s.Grow(1))
					icon("chevron-down", 16).Style(s.TextColor(formHint))
				})
				ui.Text(a.tr("分别验证跳板机与目标主机", "Verify the jump host and destination separately.")).Style(s.FontSize(12), s.TextColor(formHint))
			})
		})
	})

}
