package main

import (
	"crypto/rand"
	"net"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func (a *app) mappingEditor(old profile.Mapping) {
	if _, virtual := a.configMapping(old.ID); virtual {
		return
	}
	ids := []string{}
	for _, p := range a.data.Profiles {
		ids = append(ids, p.ID)
	}
	if len(ids) == 0 {
		return
	}
	if old.ProfileID == "" {
		old.ProfileID = ids[0]
	} else if !slices.Contains(ids, old.ProfileID) {
		old.ProfileID = ""
		ids = append([]string{""}, ids...)
	}
	if old.ID == "" {
		old.Kind = profile.Local
		old.ListenIP = "127.0.0.1"
		old.Host = "127.0.0.1"
	}
	owner, name := ui.NewSignal(old.ProfileID), ui.NewSignal(old.Name)
	bind, port := ui.NewSignal(old.ListenIP), optionalNumber(old.Port)
	host, target := ui.NewSignal(old.Host), optionalNumber(old.TargetPort)
	connect, launch := ui.NewSignal(old.OnConnect), ui.NewSignal(old.OnLaunch)
	problem := ui.NewSignal(message{})
	kinds := []string{profile.Local, profile.Remote, profile.SOCKS}
	page := ui.NewSignal(max(0, slices.Index(kinds, old.Kind)))
	title := a.tr("新建端口映射", "New port mapping")
	if old.ID != "" {
		title = a.tr("编辑端口映射", "Edit port mapping")
	}
	d := &dialog{form: true, compact: true}
	submit := func(save, start bool) {
		if _, ok := a.data.Find(owner.Peek()); !ok {
			problem.Set(failure(a.tr("请选择已保存的 SSH 档案", "Choose a saved SSH profile")))
			return
		}
		if a.runs[old.ID].running() {
			problem.Set(failure(a.tr("请先等待映射停止", "Wait for the mapping to stop")))
			return
		}
		r := profile.Mapping{ID: old.ID, Name: strings.TrimSpace(name.Peek()), ProfileID: owner.Peek(), Kind: kinds[page.Peek()], ListenIP: strings.TrimSpace(bind.Peek()), Port: parseNumber(port, 65535), OnConnect: connect.Peek(), OnLaunch: launch.Peek()}
		if r.Kind != profile.SOCKS {
			r.Host = strings.TrimSpace(host.Peek())
			r.TargetPort = parseNumber(target, 65535)
		}
		if r.ID == "" || !save && slices.Contains(a.data.Mappings, old) {
			r.ID = rand.Text()
		}
		public := !net.ParseIP(r.ListenIP).IsLoopback()
		if public {
			r.ApprovedIP = r.ListenIP
		}
		if !r.Valid() {
			switch {
			case r.Name == "":
				problem.Set(failure(a.tr("请输入映射名称", "Enter a mapping name")))
			case net.ParseIP(r.ListenIP) == nil:
				problem.Set(failure(a.tr("请输入有效的监听 IP", "Enter a valid listen IP")))
			case r.Port < 1:
				problem.Set(failure(a.tr("监听端口须为 1–65535", "Listen port must be 1–65535")))
			case r.Kind != profile.SOCKS && r.TargetPort < 1:
				problem.Set(failure(a.tr("目标端口须为 1–65535", "Target port must be 1–65535")))
			default:
				problem.Set(failure(a.tr("请检查目标主机", "Check the target host")))
			}
			return
		}
		apply := func() {
			if a.runs[r.ID].running() || a.closing {
				return
			}
			if _, ok := a.data.Find(r.ProfileID); !ok {
				return
			}
			a.storeMapping(r, save)
			if start {
				a.startMapping(r)
			}
			a.openMappings(r.ProfileID)
		}
		a.finish()
		if public {
			prompt := a.tr("其他设备可能通过此监听地址访问目标。确认允许此地址（包括自动启动）？", "Other devices may access targets through this address. Allow this listener, including automatic starts?")
			if r.Kind == profile.SOCKS {
				prompt += a.tr(" SOCKS5 无需认证。", " SOCKS5 has no authentication.")
			}
			a.ask(prompt+"\n"+r.Listen(), a.tr("允许监听", "Allow listener"), apply, func() {
				// Return to the same signals, without applying or persisting the draft.
				a.post(func() { a.show(d) })
			})
		} else {
			apply()
		}
	}
	d.build = func() {
		tabs := a.formHeader(title, "network", page, a.tr("本地转发", "Local"), a.tr("远程转发", "Remote"), "SOCKS5")
		opening := true
		formPages(page, func(i int) {
			field := formField(a.tr("名称", "Name"), name)
			if opening || !tabs.FocusWithin() {
				field.Focus()
			}
			opening = false
			problem.Set(message{})
			formRow(a.tr("SSH 连接", "SSH profile"), func() {
				ui.SelectNamed(owner, ids, func(id string) string {
					if id == "" {
						return a.tr("请选择已保存的 SSH 档案", "Choose a saved SSH profile")
					}
					return a.mappingProfile(id)
				}).Label(a.tr("所属档案", "Mapping owner")).Style(formControl(), s.Width(s.Fill))
			})
			formRuleLine()
			listen, dest := a.tr("本地监听", "Local listen"), a.tr("远端目标", "Remote target")
			if kinds[i] == profile.Remote {
				listen, dest = a.tr("远端监听", "Remote listen"), a.tr("本地目标", "Local target")
			}
			address := func(label, portLabel string, addr, number *ui.Signal[string]) {
				formField(label, addr, func() {
					ui.Text(a.tr("端口", "Port")).Style(s.MarginLeft(6), s.NoShrink(true))
					ui.TextInput(number).Label(portLabel).Style(formControl(), s.Width(88), s.NoShrink(true))
				})
			}
			address(listen, a.tr("监听端口", "Listen port"), bind, port)
			if kinds[i] == profile.SOCKS {
				formRow(a.tr("目标", "Target"), func() {
					ui.Text(a.tr("由客户端指定，仅支持 TCP CONNECT，无需认证。", "Set by client. TCP CONNECT only, no authentication.")).Style(s.TextColor(formHint), s.Grow(1), s.MinWidth(0))
				})
			} else {
				address(dest, a.tr("目标端口", "Target port"), host, target)
			}
			if kinds[i] == profile.Remote {
				formRow("", func() {
					ui.Text(a.tr("监听范围和端口受服务器配置限制。", "Server policy controls port and exposure.")).Style(s.FontSize(12), s.TextColor(formHint), s.Grow(1), s.MinWidth(0))
				})
			}
			formRuleLine()
			formRow(a.tr("自动启动", "Auto-start"), func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16), s.Wrap(true)).Children(func() {
					ui.Checkbox(connect, a.tr("SSH 终端连接后", "On terminal connection"))
					ui.Checkbox(launch, a.tr("应用启动时", "On app launch"))
				})
			})
		})
		formFooter(func() {
			// Leave room for the first field at maximum zoom. The footer
			// still wraps for validation messages and longer labels.
			narrow := func() bool { return a.c.Size().Get().Width < 500 }
			ui.Show(func() bool { return !narrow() || problem.Get().text != "" }, func() { formMessage(problem) })
			compact := s.PaddingX(func() float32 {
				if narrow() {
					return 5
				}
				return 12
			})
			formButton(a.tr("取消", "Cancel"), a.cancelForm).Style(compact, s.Background(s.Transparent), s.BorderWidth(0))
			formButton(a.tr("仅启动", "Start only"), func() { submit(false, true) }).Style(compact)
			formButton(a.tr("仅保存", "Save only"), func() { submit(true, false) }).Style(compact)
			primaryAction(a.tr("保存并启动", "Save & start")).Style(compact).OnClick(func() { submit(true, true) })
		})
	}
	a.show(d)
}
