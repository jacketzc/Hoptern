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

type termForm struct{ family, palette, points, height *ui.Signal[string] }

func terminalForm(v profile.Terminal) termForm {
	if v.Palette == "" {
		v.Palette = "auto"
	}
	return termForm{ui.NewSignal(v.Family), ui.NewSignal(v.Palette), number(v.Points), number(v.LineHeight)}
}

func (f termForm) read() (profile.Terminal, bool) {
	v := profile.Terminal{Family: strings.TrimSpace(f.family.Peek()), Palette: f.palette.Peek(), Points: parseNumber(f.points, 32), LineHeight: parseNumber(f.height, 200)}
	return v, (v.Points == 0 || v.Points >= 8) && (v.LineHeight == 0 || v.LineHeight >= 80)
}

func (a *app) terminalEditor(f termForm, local bool) {
	field(a.tr("字体", "Font"), f.family)
	if local {
		field(a.tr("字号 pt", "Size pt"), f.points)
	}
	field(a.tr("行高 %", "Line height %"), f.height)
	ui.Text(a.tr("字号 8–32，行高 80–200。0 表示默认", "Size 8–32, line height 80–200. Use 0 for defaults."))
	ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(a.tr("终端配色", "Terminal palette"))
		ui.Select(f.palette, []string{"auto", "light", "dark"}).Style(s.Width(180))
	})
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
	timeout, keepalive := number(p.Timeout), number(p.Keepalive)
	problem := ui.NewSignal("")
	remember, forget := ui.NewSignal(false), ui.NewSignal(false)
	alg := algorithms(p.Algorithms, p.Legacy)
	alg.inherited = a.data.Settings.Algorithms
	term := terminalForm(p.Terminal)
	page := ui.NewSignal(0)
	d := &dialog{restore: a.current.Peek(), cancel: func() { secret.Set("") }}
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
		submit := func(save, connect, test bool) {
			if a.writing {
				return
			}
			if p.ID != "" {
				if current, ok := a.saved(p.ID); !ok || current != p {
					problem.Set(a.tr("档案已改变，请重新打开", "Profile changed. Reopen the editor."))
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
					problem.Set(a.tr("请选择跳板档案或改用直连", "Choose a jump host or switch to Direct"))
					return
				}
			}
			q.Timeout, q.Keepalive = parseNumber(timeout, 86400), parseNumber(keepalive, 86400)
			q.Algorithms, q.Legacy = alg.values.Peek(), alg.legacy.Peek()
			var ok bool
			q.Terminal, ok = term.read()
			if q.Prepare() != nil || !ok || strings.Contains(q.Group, "//") || !a.data.ValidJump(q) {
				problem.Set(a.tr("请检查地址、用户、密钥路径、分组、跳板与终端参数", "Check address, user, key path, group, jump and terminal settings"))
				return
			}
			data := a.data
			if forget.Peek() || q.Binding != data.Binding(q) {
				data = retire(data, q)
				q.CredentialRef = ""
				q.Binding = ""
			}
			if err := remote.Validate(destination(data, q)); err != nil {
				problem.Set(err.Error())
				return
			}
			input := secret.Peek()
			if test {
				if a.testing != nil {
					problem.Set(a.tr("已有测试进行中", "A test is already running"))
					return
				}
				secret.Set("")
				a.finish()
				a.testProfile(q, input, func(msg string) { problem.Set(msg); a.show(d) })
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
						problem.Set(a.tr("请输入要保存的秘密", "Enter a value to save"))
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
		ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			for i, label := range []string{a.tr("基本", "Basic"), a.tr("高级", "Advanced"), a.tr("算法", "Algorithms"), a.tr("终端", "Terminal")} {
				ui.Button(label).OnClick(func() { page.Set(i) })
			}
		})
		ui.Column().Style(s.Gap(7), s.Shrink(1), s.Width(s.Fill), s.Overflow(s.Scroll)).Children(func() {
			ui.DynamicOn(page.Get, func(n int) {
				switch n {
				case 1:
					field(a.tr("超时 秒", "Timeout s"), timeout)
					field(a.tr("保活 秒", "Keepalive s"), keepalive)
					ui.Text(a.tr("0 继承全局设置。", "0 inherits global settings."))
				case 2:
					a.algorithmEditor(alg, false)
				case 3:
					a.terminalEditor(term, true)
				default:
					field(a.tr("名称", "Name"), name)
					field(a.tr("分组", "Group"), group, func() {
						ui.Button(a.tr("已有分组", "Groups")).PopoverMenuButton(func(m *ui.Menu) {
							m.Item(a.tr("不分组", "Ungrouped")).OnClick(func() { group.Set("") })
							for _, g := range a.data.Groups {
								m.Item(g.Path).OnClick(func() { group.Set(g.Path) })
							}
						})
					}).Placeholder("Work/Dev")
					h := field(a.tr("主机", "Host"), host)
					field(a.tr("端口", "Port"), port)
					u := field(a.tr("用户", "User"), user)
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(a.tr("连接方式", "Connection")).Style(s.Width(106))
						ui.RadioGroup(func() {
							ui.Radio(viaJump, false, a.tr("直连", "Direct"))
							ui.Radio(viaJump, true, a.tr("跳板", "Jump host"))
						}).Style(s.Direction(s.Horizontal), s.Gap(16))
					})
					ui.Show(viaJump, func() {
						ui.Button(a.tr("选择跳板", "Select jump host")).PopoverMenuButton(func(m *ui.Menu) {
							choices := 0
							for _, j := range a.data.Profiles {
								if j.ID == p.ID || j.JumpID != "" {
									continue
								}
								choices++
								m.Item(j.Name + " · " + endpoint(j)).Radio(jump.Peek() == j.ID).OnClick(func() { jump.Set(j.ID) })
							}
							if choices == 0 {
								m.Item(a.tr("请先保存一个直连档案", "Save a direct profile first")).Disabled(true)
							}
						})
						ui.Text(func() string {
							if j, ok := a.saved(jump.Get()); ok {
								return j.Name + " · " + endpoint(j) + " → " + host.Get()
							}
							return a.tr("跳板和目标分别验证。", "Each host is verified separately.")
						})
					})
					ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
						ui.Text(a.tr("认证方式", "Authentication"))
						ui.Select(auth, []string{"password", "key", "agent", "interactive"}).Style(s.Width(200))
					})
					ui.DynamicOn(auth.Get, func(method string) {
						key := ui.NewSignal(method == "key")
						switch method {
						case "agent":
							field(a.tr("指纹", "Fingerprint"), fingerprint, func() {
								ui.Button(a.tr("读取身份", "List keys")).OnClick(func() {
									a.jobs.Go(func() {
										ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
										defer cancel()
										ids, err := remote.AgentIdentities(ctx)
										a.post(func() {
											if len(a.dialogs) == 0 || a.dialogs[0] != d || auth.Peek() != "agent" {
												return
											}
											if err != nil || len(ids) == 0 {
												problem.Set(a.tr("Agent 不可用或无身份", "Agent unavailable or empty"))
												return
											}
											problem.Set(fmt.Sprintf("%d SSH Agent", len(ids)))
											// Discovery is read-only. Only an explicit choice changes the fingerprint.
											agentIDs.Set(strings.Join(ids, ","))
										})
									})
								})
							})
							ui.Dynamic(func() {
								for _, id := range strings.Split(agentIDs.Get(), ",") {
									if id != "" {
										ui.Button(id).OnClick(func() { fingerprint.Set(id) })
									}
								}
							})
						case "interactive":
							ui.Text("Keyboard Interactive")
						default:
							if key.Peek() {
								field(a.tr("私钥路径", "Key path"), path, func() { ui.Button(a.tr("浏览…", "Browse…")).OnClick(func() { a.pickKey(key, path, problem) }) })
							}
							input := field(a.authLabel(key.Peek()), secret).Password(true).OnSubmit(func() { submit(p.ID != "", true, false) })
							if host.Peek() != "" && user.Peek() != "" {
								input.Focus()
							}
							ui.Switch(remember, a.tr("保存档案时记住密码或口令（Secret Service）", "Remember in Secret Service when saving profile"))
						}
					})
					if p.CredentialRef != "" {
						ui.Switch(forget, a.tr("已保存 · 保存时清除", "Saved · clear on save"))
					}
					if host.Peek() == "" {
						h.Focus()
					} else if user.Peek() == "" {
						u.Focus()
					}
				}
			})
		})
		ui.Text(problem).Style(s.TextColor(danger), s.MaxHeight(52), s.Overflow(s.Scroll))
		a.actions(func() {
			ui.Button(a.tr("测试连接", "Test")).OnClick(func() { submit(false, false, true) })
			if p.ID == "" {
				ui.Button(a.tr("仅连接", "Connect once")).OnClick(func() { submit(false, true, false) })
			}
			ui.Button(a.tr("保存", "Save")).OnClick(func() { submit(true, false, false) })
			ui.PrimaryButton(a.tr("保存并连接", "Save & connect")).OnClick(func() { submit(true, true, false) })
		})
	}
	a.show(d)
}
