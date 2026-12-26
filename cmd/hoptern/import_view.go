package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/xshell"
)

func (a *app) xshellAuthStatus(e xshell.AuthEvidence) []string {
	var status []string
	if e.Password {
		status = append(status, a.tr("有密码记录", "Password present"))
	}
	if e.UserKey {
		switch {
		case e.KeyUnresolved:
			status = append(status, a.tr("密钥引用重复或无效，请确认", "Duplicate or invalid key reference"))
		case e.KeyMatches == 0:
			status = append(status, a.tr("有密钥引用，未匹配 .pri", "Key reference, no .pri match"))
		case e.KeyMatches == 1:
			status = append(status, a.tr("已匹配同名 .pri", "Matching .pri name"))
		default:
			status = append(status, a.tr("密钥引用匹配多个 .pri", "Multiple .pri matches"))
		}
	}
	if e.Passphrase {
		status = append(status, a.tr("有私钥口令记录", "Passphrase present"))
	}
	return status
}

func (a *app) importRows(v *importView, policy *ui.Signal[string], policies []string, pickKeys func(mygo.OpenDialogOptions) ([]string, error)) {
	sessions := v.src.sessionSource() != ""
	if v.src.tabby != nil {
		a.tabbyHeader(v, pickKeys)
	}
	if v.src.xshell {
		if v.src.sourceName != "" {
			ui.Text(v.src.sourceName).Tooltip(v.src.sourceName).Style(s.SingleLine(true), s.Width(s.Fill), s.FontWeight(s.Semibold))
		}
		ui.Text(a.tr("默认直连，导入不会联网。需要跳板机时请先编辑。密码和私钥口令可在首次打开时填写并选择记住。", "Sessions default to Direct. Import never connects. Edit before connecting if you need a jump host. Enter and optionally save credentials on first use.")).Style(s.Width(s.Fill))
		if v.src.privateKeys > 0 {
			ui.Text(fmt.Sprintf(a.tr("归档中有 %d 个 .pri 文件，仅按名称匹配，不导入内容。", "Archived .pri files (%d) are matched by name only. Their contents are not imported."), v.src.privateKeys)).Style(s.Width(s.Fill), s.TextColor(formHint))
		}
		a.xshellKeyPicker(v, pickKeys)
	}
	formField(a.tr("目标分组", "Group"), v.prefix).Placeholder(a.tr("留空放在根目录", "Leave blank for root"))
	ui.Checkbox(v.flat, a.tr("放到同一分组", "Flatten hierarchy"))
	if len(v.src.Auth) > 0 {
		ui.Checkbox(v.configOnly, a.tr("仅恢复配置，忽略密码、私钥内容和口令", "Configuration only, omit secrets and key contents"))
	}
	if len(v.checked) > 0 {
		a.importChecks(v.checked)
	}
	ui.Dynamic(func() {
		local := v.localKeys.Get()
		v.prefix.Get()
		v.flat.Get()
		for _, c := range v.checked {
			c.Get()
		}
		mode := profile.DuplicatePolicy(slices.Index(policies, policy.Get()))
		v.configOnly.Get()
		v.replaceSecrets.Get()
		req := v.request()
		sel := v.snapshot()
		base := a.data
		badges := make(map[string]*ui.Signal[bool], len(req.auth))
		for id := range req.auth {
			badges[id] = ui.NewSignal(false)
		}
		summary := ui.NewSignal(a.tr("正在计算…", "Calculating…"))
		ui.Text(summary.Get).Style(s.Width(s.Fill))
		// Coalesce rapid selection changes. At most one plan per dialog is
		// being computed and only the latest snapshot is waiting.
		run := func() {
			v.previewBusy = true
			a.jobs.Go(func() {
				b, err := sel.selection()
				var plan profile.ImportPlan
				if err == nil {
					plan, err = req.plan(b, base, mode)
				}
				secrets, keys := req.resolve(plan, base)
				required := approvals(plan, base, keys)
				a.post(func() {
					v.previewBusy = false
					if next := v.pendingPreview; next != nil {
						v.pendingPreview = nil
						next()
						return
					}
					if required != v.required.Peek() {
						v.expose.Set(false)
						v.keyConsent.Set(false)
						v.required.Set(required)
					}
					for src, badge := range badges {
						id := plan.IDs[src]
						badge.Set(err == nil && (secrets[id] != "" || keys[id] != nil))
					}
					switch {
					case sessions && len(sel.ids) == 0:
						summary.Set(a.tr("请至少勾选一个会话", "Select at least one session"))
					case sessions && err != nil:
						summary.Set(a.tr("请检查分组和重复项，或选择重命名副本。", "Check the group and duplicates, or choose Rename copies."))
					case sessions:
						summary.Set(fmt.Sprintf(a.tr("已选 %d / %d 个会话 · 重复 %d", "Selected %d of %d · Duplicates %d"), len(sel.ids), len(v.checked), plan.Summary.Duplicate))
					case err != nil:
						summary.Set(a.tr("请补齐用户名和跳板，检查冲突或取消勾选。", "Supply users and jumps, check conflicts or deselect rows."))
					default:
						summary.Set(fmt.Sprintf(a.tr("新增 %d · 重复 %d · 映射 %d · 收藏 %d", "New %d · Duplicates %d · Mappings %d · Favorites %d"), plan.Summary.New, plan.Summary.Duplicate, len(b.Mappings), len(b.Favorites)) + a.importAuthSummary(req, len(secrets), len(keys)))
					}
				})
			})
		}
		if v.previewBusy {
			v.pendingPreview = run
		} else {
			run()
		}
		a.importFailures(v.src.failed)
		if len(v.checked) == 0 {
			return
		}
		if !sessions {
			ui.Text(a.tr("名称 · 分组 · 地址 · 认证 · 状态", "Name · Group · Address · Authentication · Status")).Style(s.TextColor(formHint))
		}
		required := map[string]bool{}
		names := map[string]string{}
		for _, p := range v.src.Backup.Profiles {
			names[p.ID] = p.Name
			if v.checked[p.ID].Peek() {
				required[p.JumpID] = true
			}
		}
		for _, p := range v.src.Backup.Profiles {
			group := v.prefix.Peek()
			if !v.flat.Peek() {
				group = strings.Trim(group+"/"+p.Group, "/")
			}
			auth := p.Auth
			if auth == "" {
				auth = "password"
				if p.KeyPath != "" {
					auth = "key"
				}
			}
			var status []string
			if stats := v.src.tabby; stats != nil {
				status = a.tabbyStatus(p, stats.keyCounts[p.ID])
			}
			if row, ok := v.src.xshellRows[p.ID]; ok {
				if row.hasRouteSettings {
					status = append(status, a.tr("直连，未导入代理或跳板", "Direct, proxy or jump settings skipped"))
				}
				status = append(status, a.xshellAuthStatus(row.evidence)...)
			}
			if auth == "pending" && sessions && mode == profile.Overwrite && !p.RoutePending {
				status = append(status, a.tr("首次打开时按需补充", "Finish setup on first open if needed"))
			} else if auth == "pending" {
				status = append(status, a.tr("首次打开时补充", "Finish setup on first open"))
			}
			if !v.checked[p.ID].Peek() && required[p.ID] {
				status = append(status, a.tr("必需跳板，仅导入连接配置", "Required jump, configuration only"))
			}
			if p.JumpID != "" {
				status = append(status, a.tr("经由 ", "via ")+names[p.JumpID])
			}
			for _, q := range a.data.Profiles {
				if q.ID == p.ID || q.Group == group && q.Name == strings.TrimSpace(p.Name) {
					status = append(status, policy.Peek())
					break
				}
				if q.Host == p.Host && q.Port == p.Port && q.User == p.User && q.Name != p.Name {
					status = append(status, a.tr("同一目标", "Same endpoint"))
				}
			}
			if len(status) == 0 {
				status = append(status, a.tr("就绪", "Ready"))
			}
			if version := v.src.xshellRows[p.ID].version; version != "" {
				status = append(status, "Xshell "+version)
			}
			label := fmt.Sprintf("%s · /%s · %s@%s:%d · %s · %s", p.Name, group, p.User, p.Host, p.Port, auth, strings.Join(status, ", "))
			if sessions {
				address := fmt.Sprintf("%s:%d", p.Host, p.Port)
				if p.User != "" {
					address = p.User + "@" + address
				}
				label = strings.TrimPrefix(group+"/"+p.Name, "/") + " · " + address + " · " + strings.Join(status, " · ")
			}
			row := func(text string) {
				ui.Checkbox(v.checked[p.ID], text).Tooltip(text).Style(s.Width(s.Fill))
			}
			if badge := badges[p.ID]; badge != nil {
				ui.Dynamic(func() {
					if badge.Get() {
						row(label + ", " + a.tr("含认证数据", "Includes authentication data"))
					} else {
						row(label)
					}
				})
			} else {
				row(label)
			}
			if local != nil && v.checked[p.ID].Peek() {
				a.xshellKeyChoice(local, p.ID)
			}
		}
	})
}

func (a *app) importFailures(problems []string) {
	if len(problems) > 0 {
		counts := map[string]int{}
		for _, code := range problems {
			counts[code]++
		}
		for code, n := range counts {
			reason := a.tr("记录损坏或字段无效", "Malformed record or invalid field")
			switch code {
			case "protocol":
				reason = a.tr("非 SSH", "Not SSH")
			case "version":
				reason = a.tr("版本缺失或不支持", "Missing or unsupported version")
			case "encoding":
				reason = a.tr("编码无效", "Invalid encoding")
			}
			ui.Text(fmt.Sprintf("%s (%s) × %d", reason, code, n))
		}
	}
}

func (a *app) importChecks(checks map[string]*ui.Signal[bool]) {
	set := func(on bool) {
		for _, c := range checks {
			c.Set(on)
		}
	}
	ui.Row().Style(s.Gap(8)).Children(func() {
		formButton(a.tr("全选", "Select all"), func() { set(true) })
		formButton(a.tr("取消全选", "Clear all"), func() { set(false) })
	})
}
