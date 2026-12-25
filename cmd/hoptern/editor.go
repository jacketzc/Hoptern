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

func number(n int) *ui.Signal[string] { return ui.NewSignal(strconv.Itoa(n)) }

func parseNumber(v *ui.Signal[string], max int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v.Peek()))
	if err != nil || n < 0 || n > max {
		return -1
	}
	return n
}

type setupCheck struct {
	missing func() bool
	control ui.Element
}

// Keep the warning visible when a required control receives keyboard focus.
func (check *setupCheck) mark(control ui.Element) {
	check.control = control
	control.Style(s.When(check.missing, s.BorderWidth(2), s.BorderColor(danger), s.Focused(s.BorderColor(danger))))
}

func (check *setupCheck) hint(text string) {
	ui.Show(check.missing, func() {
		formRow("", func() {
			ui.Text(text).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(danger))
		})
	})
}

func (a *app) editor(p profile.Profile) {
	a.editProfile(p, profileEditorOptions{})
}

type profileEditorOptions struct {
	removedJump  bool
	revealOnSave bool
}

func (a *app) editProfile(p profile.Profile, options profileEditorOptions) {
	if p.Port == 0 {
		p.Port = 22
	}
	name, group, host, port, user, path, secret := ui.NewSignal(p.Name), ui.NewSignal(p.Group), ui.NewSignal(p.Host), number(p.Port), ui.NewSignal(p.User), ui.NewSignal(p.KeyPath), ui.NewSignal("")
	method := p.Method()
	if method == "pending" && p.AuthHint != "" {
		method = p.AuthHint
	}
	auth := ui.NewSignal(method)
	fingerprint := ui.NewSignal(p.AgentFingerprint)
	agentIDs := ui.NewSignal("")
	route := ui.NewSignal("direct")
	if p.RoutePending {
		route.Set("")
	} else if p.JumpID != "" {
		route.Set("jump")
	}
	jump := ui.NewSignal(p.JumpID)
	timeout, keepalive := optionalNumber(p.Timeout), optionalNumber(p.Keepalive)
	problem := ui.NewSignal(message{})
	remember, forget := ui.NewSignal(false), ui.NewSignal(false)
	pending := p.Auth == "pending"
	check := func(empty func() bool) *setupCheck {
		return &setupCheck{missing: func() bool { return pending && empty() }}
	}
	missingHost := check(func() bool { return strings.TrimSpace(host.Get()) == "" })
	missingPort := check(func() bool { return strings.TrimSpace(port.Get()) == "" })
	missingUser := check(func() bool { return strings.TrimSpace(user.Get()) == "" })
	missingRoute := check(func() bool { return route.Get() == "" })
	missingJump := check(func() bool { return route.Get() == "jump" && jump.Get() == "" })
	missingAuth := check(func() bool { return auth.Get() == "pending" })
	missingKey := check(func() bool { return auth.Get() == "key" && strings.TrimSpace(path.Get()) == "" })
	missingSecret := check(func() bool { return remember.Get() && secret.Get() == "" })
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
			route.Get()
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
			route.Get()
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
		confirmation := ui.NewSignal[*jumpChange](nil)
		d.dismissChild = func() bool {
			if confirmation.Peek() == nil {
				return false
			}
			confirmation.Set(nil)
			return true
		}
		attempt := func(save, connect, test, manage bool, approved *jumpChange) {
			if a.writing || confirmation.Peek() != nil || !a.modal.Peek() || len(a.dialogs) == 0 || a.dialogs[0] != d {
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
			if pending {
				for _, field := range []*setupCheck{missingHost, missingPort, missingUser, missingRoute, missingJump, missingAuth, missingKey, missingSecret} {
					if !field.missing() || field == missingSecret && !save {
						continue
					}
					page.Set(0)
					// The Basic tab may need to rebuild its controls first.
					a.post(func() {
						if len(a.dialogs) > 0 && a.dialogs[0] == d && page.Peek() == 0 && field.missing() {
							field.control.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Center, NearestContainer: true})
						}
					})
					return
				}
				q.RoutePending, q.AuthHint = false, ""
			}
			q.JumpID = ""
			if route.Peek() == "jump" {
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
					if options.revealOnSave {
						a.revealProfileID = saved.ID
					}
					a.selected.Set(saved.ID)
				}
				if manage {
					a.openMappings(saved.ID)
				} else if connect {
					a.connect(saved, input, nil)
				}
			}
			if save {
				store := remember.Peek() && (q.Auth == "password" || q.Auth == "key")
				if store && input == "" {
					problem.Set(failure(a.tr("请输入要保存的秘密", "Enter a value to save")))
					return
				}
				data = data.With(q, false)
				if options.revealOnSave {
					// Change only the draft snapshot until the save succeeds.
					data.Groups = slices.Clone(data.Groups)
					for i, g := range data.Groups {
						if inGroup(q.Group, g.Path) {
							data.Groups[i].Folded = false
						}
					}
				}
				if p.ID != "" {
					targets := affectedJumpTargets(a.data, data, p.ID)
					if approved != nil && (approved.jump != q || !slices.Equal(approved.targets, targets)) {
						problem.Set(failure(a.tr("受影响的连接已改变，请重新保存", "Affected connections changed. Save again to review.")))
						return
					}
					if approved == nil && len(targets) > 0 {
						confirmation.Set(&jumpChange{jump: q, targets: targets, connect: connect, manage: manage})
						return
					}
				}
				data = data.Reconcile()
				if store || options.revealOnSave {
					// A group draft must be durable before reveal or any follow-up.
					// Session-only input stays with the editor.
					var credential string
					if store {
						credential, input = input, ""
					}
					a.persistEditorProfile(data, q.ID, credential, problem, finish)
					return
				}
				a.data = data
				a.save()
			}
			finish(q)
		}
		submit := func(save, connect, test, manage bool) { attempt(save, connect, test, manage, nil) }
		a.jumpConfirmation(confirmation, func(change *jumpChange) {
			attempt(true, change.connect, false, change.manage, change)
		})
		title := a.tr("新建 SSH 连接", "New SSH connection")
		if p.ID != "" {
			title = a.tr("编辑 SSH 连接", "Edit SSH connection") + " · " + p.Name
		}
		if pending {
			title = a.tr("补充 SSH 连接信息", "Finish SSH setup") + " · " + p.Name
		}
		tabs := a.formHeader(title, "server", page, a.tr("基本", "Basic"), a.tr("高级", "Advanced"), a.tr("算法", "Algorithms"), a.tr("终端", "Terminal"), a.mappingTitle())
		opening := true
		formPages(page, func(n int) {
			initial := opening
			opening = false
			switch n {
			case 1:
				a.timers(timeout, keepalive, false)
			case 2:
				a.algorithmEditor(alg, false)
			case 4:
				for _, r := range a.mappingRules() {
					if r.ProfileID == p.ID {
						ui.Text(r.Name + " · " + a.mappingKind(r.Kind) + " · " + r.Listen() + " → " + a.mappingTarget(r))
					}
				}
				formButton(a.tr("保存连接并管理映射", "Save profile & manage mappings"), func() { submit(true, false, false, true) })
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
					missingPort.mark(ui.TextInput(port).Label(a.tr("端口", "Port")).Style(formControl(), s.Width(88), s.NoShrink(true)))
				})
				missingHost.mark(h.Element)
				missingHost.hint(a.tr("请填写主机地址", "Enter a host address"))
				missingPort.hint(a.tr("请填写端口", "Enter a port"))
				u := formField(a.tr("用户名", "Username"), user)
				missingUser.mark(u.Element)
				missingUser.hint(a.tr("请填写用户名", "Enter a username"))
				a.routeField(p.ID, route, jump, host, missingRoute, missingJump)
				if options.removedJump {
					ui.Show(func() bool { return route.Get() == "direct" }, func() {
						ui.Text(a.tr("已移除 ProxyJump，当前为直连。如需跳板，请选择“通过跳板机”并指定已保存的档案。", "ProxyJump removed. Direct is selected. Choose Jump host to pick a saved profile.")).Style(s.TextColor(danger))
					})
				}
				formRuleLine()
				formRow(a.tr("认证方式", "Authentication"), func() {
					missingAuth.mark(ui.SelectNamed(auth, []string{"password", "key", "agent", "interactive"}, func(v string) string {
						switch v {
						case "pending":
							return a.tr("待补充", "Pending")
						case "password":
							return a.tr("密码", "Password")
						case "key":
							return a.tr("私钥", "Private key")
						case "agent":
							return "SSH Agent"
						default:
							return a.tr("交互式认证", "Keyboard interactive")
						}
					}).Style(formControl(), s.Width(s.Fill)))
				})
				ui.DynamicOn(auth.Get, func(method string) {
					key := ui.NewSignal(method == "key")
					switch method {
					case "pending":
						missingAuth.hint(a.tr("请选择认证方式", "Choose an authentication method"))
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
							keyInput := formField(a.tr("私钥路径", "Key path"), path, func() { formButton(a.tr("浏览…", "Browse…"), func() { a.pickKey(key, path, problem) }) })
							missingKey.mark(keyInput.Element)
							missingKey.hint(a.tr("请选择本机私钥", "Choose a local private key"))
						}
						label, saveLabel, placeholder := a.tr("密码", "Password"), a.tr("保存时记住密码", "Remember password on save"), a.tr("输入密码", "Enter password")
						if key.Peek() {
							label, saveLabel, placeholder = a.tr("私钥口令", "Passphrase"), a.tr("保存时记住口令", "Remember passphrase on save"), a.tr("可选", "Optional")
						}
						input := formField(label, secret).Placeholder(placeholder).Password(true).OnSubmit(func() { submit(p.ID != "", true, false, false) })
						missingSecret.mark(input.Element)
						missingSecret.hint(a.tr("请输入要保存的值，或取消勾选记住选项", "Enter a value to save or uncheck Remember"))
						if (initial || !tabs.FocusWithin()) && host.Peek() != "" && user.Peek() != "" && !missingRoute.missing() && !missingJump.missing() && !missingKey.missing() {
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
				if !initial && tabs.FocusWithin() {
					return
				}
				if host.Peek() == "" {
					h.Focus()
				} else if user.Peek() == "" {
					u.Focus()
				}
			}
		})
		formFooter(func() {
			formButton(a.tr("测试连接", "Test"), func() { submit(false, false, true, false) })
			formMessage(problem)
			a.cancelButton()
			if p.ID == "" {
				formButton(a.tr("仅连接", "Connect once"), func() { submit(false, true, false, false) })
			}
			formButton(a.tr("保存", "Save"), func() { submit(true, false, false, false) })
			primaryAction(a.tr("保存并连接", "Save & connect")).OnClick(func() { submit(true, true, false, false) })
		})
	}
	a.show(d)
}

func (a *app) routeField(id string, route, jump, host *ui.Signal[string], missingRoute, missingJump *setupCheck) {
	formRow(a.tr("连接方式", "Connection"), func() {
		missingRoute.mark(ui.RadioGroup(func() {
			ui.Radio(route, "direct", a.tr("直连", "Direct"))
			ui.Radio(route, "jump", a.tr("通过跳板机", "Jump host"))
		}).Style(s.Direction(s.Horizontal), s.Gap(16), s.Wrap(true), s.Radius(5),
			s.When(missingRoute.missing, s.Padding(5, 8))))
	})
	missingRoute.hint(a.tr("原代理设置未导入，请选择直连或通过跳板机", "Proxy settings were not imported. Choose Direct or Jump host"))
	ui.Show(func() bool { return route.Get() == "jump" }, func() {
		formRow(a.tr("跳板机", "Jump host"), func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				summary := func() string {
					if j, ok := a.saved(jump.Get()); ok {
						return j.Name + " · " + endpoint(j) + " → " + host.Get()
					}
					return a.tr("选择跳板", "Select jump host")
				}
				missingJump.mark(ui.ButtonBase().Style(formControl(), s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.PaddingX(11), s.Gap(6)).Tooltip(summary).PopoverMenuButton(func(m *ui.Menu) {
					choices := 0
					for _, j := range a.data.Profiles {
						if j.ID == id || j.JumpID != "" || j.Method() == "pending" {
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
				}))
				ui.Text(func() string {
					if missingJump.missing() {
						return a.tr("请选择已保存的跳板机", "Choose a saved jump host")
					}
					return a.tr("分别验证跳板机与目标主机", "Verify the jump host and destination separately.")
				}).Style(s.FontSize(12), s.TextColor(formHint), s.When(missingJump.missing, s.TextColor(danger)))
			})
		})
	})

}
