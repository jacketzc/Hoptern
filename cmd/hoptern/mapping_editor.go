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
	ids := []string{}
	for _, p := range a.data.Profiles {
		ids = append(ids, p.ID)
	}
	if len(ids) == 0 {
		return
	}
	if old.ProfileID == "" {
		old.ProfileID = ids[0]
	}
	if old.ID == "" {
		old.Kind = profile.Local
		old.ListenIP = "127.0.0.1"
		old.Host = "127.0.0.1"
	}
	owner, kind, name := ui.NewSignal(old.ProfileID), ui.NewSignal(old.Kind), ui.NewSignal(old.Name)
	bind, port := ui.NewSignal(old.ListenIP), optionalNumber(old.Port)
	host, target := ui.NewSignal(old.Host), optionalNumber(old.TargetPort)
	connect, launch := ui.NewSignal(old.OnConnect), ui.NewSignal(old.OnLaunch)
	problem := ui.NewSignal(message{})
	page := ui.NewSignal(0)
	submit := func(save, start bool) {
		if a.runs[old.ID].running() {
			problem.Set(failure(a.tr("请先等待映射停止", "Wait for the mapping to stop")))
			return
		}
		r := profile.Mapping{ID: old.ID, Name: strings.TrimSpace(name.Peek()), ProfileID: owner.Peek(), Kind: kind.Peek(), ListenIP: strings.TrimSpace(bind.Peek()), Port: parseNumber(port, 65535), OnConnect: connect.Peek(), OnLaunch: launch.Peek()}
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
			problem.Set(failure(a.tr("检查名称、监听 IP、目标及端口 (1–65535)", "Check name, listen IP, target and ports (1–65535)")))
			return
		}
		apply := func() {
			if a.runs[r.ID].running() || a.closing {
				return
			}
			if _, ok := a.saved(r.ProfileID); !ok {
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
			a.ask(a.tr("非回环监听可能允许其他设备通过此映射访问目标。SOCKS5 无需认证。确认允许此地址（包括自动启动）？", "Other devices may access targets through this listener. SOCKS5 has no authentication. Allow this address, including automatic starts?")+"\n"+r.Listen(), a.tr("允许监听", "Allow listener"), apply, nil)
		} else {
			apply()
		}
	}
	a.show(&dialog{form: true, build: func() {
		a.formHeader(a.mappingTitle(), "network", page, a.tr("规则", "Rule"))
		formPages(page, func(int) {
			formField(a.tr("名称", "Name"), name).Focus()
			formRow(a.tr("连接", "Profile"), func() { ui.SelectNamed(owner, ids, a.mappingProfile).Style(formControl(), s.Width(s.Fill)) })
			formRow(a.tr("类型", "Type"), func() {
				ui.SelectNamed(kind, []string{profile.Local, profile.Remote, profile.SOCKS}, a.mappingKind).Style(formControl(), s.Width(s.Fill))
			})
			ui.DynamicOn(kind.Get, func(k string) {
				direction := a.tr("本地监听 → 远端目标", "Local listener → remote target")
				switch k {
				case profile.Remote:
					direction = a.tr("远端监听 → 本地目标。监听范围和端口受服务器配置限制。", "Remote listener → local target. Server policy controls port and exposure.")
				case profile.SOCKS:
					direction = a.tr("本地监听 → 经 SSH 访问客户端指定的目标，仅 TCP CONNECT，无认证。", "Local listener → client destination over SSH. TCP CONNECT only, no authentication.")
				}
				ui.Text(direction).Style(s.TextColor(formHint))
				formField(a.tr("监听 IP", "Listen IP"), bind, func() {
					ui.TextInput(port).Placeholder(a.tr("端口", "Port")).Label(a.tr("监听端口", "Listen port")).Style(formControl(), s.Width(90))
				})
				if k != profile.SOCKS {
					formField(a.tr("目标主机", "Target host"), host, func() {
						ui.TextInput(target).Placeholder(a.tr("端口", "Port")).Label(a.tr("目标端口", "Target port")).Style(formControl(), s.Width(90))
					})
				}
			})
			ui.Checkbox(connect, a.tr("交互终端连接时启动", "Start on terminal connection"))
			ui.Checkbox(launch, a.tr("应用启动时启动", "Start on app launch"))
		})
		formFooter(func() {
			formMessage(problem)
			a.cancelButton()
			formButton(a.tr("仅启动", "Start only"), func() { submit(false, true) })
			formButton(a.tr("仅保存", "Save only"), func() { submit(true, false) })
			primaryAction(a.tr("保存并启动", "Save & start")).OnClick(func() { submit(true, true) })
		})
	}})
}
