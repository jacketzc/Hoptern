package main

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func (a *app) importRows(v *importView, policy *ui.Signal[string], policies []string) {
	formField(a.tr("目标分组", "Group"), v.prefix).Placeholder(a.tr("留空放在根目录", "Leave blank for root"))
	ui.Checkbox(v.flat, a.tr("放到同一分组", "Flatten hierarchy"))
	if v.src.xshell || len(v.src.Auth) > 0 {
		ui.Checkbox(v.configOnly, a.tr("仅恢复配置，忽略密码、私钥内容和口令", "Configuration only, omit secrets and key contents"))
	}
	if len(v.checked) > 0 {
		a.importChecks(v.checked)
	}
	ui.Dynamic(func() {
		v.revision.Get()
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
					plan, err = b.Plan(base, mode)
				}
				_, keys := req.resolve(plan, base)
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
					if err != nil {
						summary.Set(a.tr("请补齐用户名和跳板，检查冲突或取消勾选。", "Supply users and jumps, check conflicts or deselect rows."))
					} else {
						summary.Set(fmt.Sprintf(a.tr("新增 %d · 重复 %d · 映射 %d · 收藏 %d", "New %d · Duplicates %d · Mappings %d · Favorites %d"), plan.Summary.New, plan.Summary.Duplicate, len(b.Mappings), len(b.Favorites)))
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
		ui.Text(a.tr("名称 · 分组 · 地址 · 认证 · 状态", "Name · Group · Address · Authentication · Status")).Style(s.TextColor(formHint))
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
			if p.User == "" {
				status = append(status, a.tr("缺用户名", "Missing user"))
			}
			if v.src.routes[p.ID] {
				status = append(status, a.tr("代理未还原，请选择路线", "Unresolved proxy, choose route"))
			}
			if v.src.keyNeeded[p.ID] && auth == "pending" {
				status = append(status, a.tr("请另选 OpenSSH 私钥", "Select an OpenSSH key"))
			}
			if auth == "pending" {
				status = append(status, a.tr("认证待补，无法连接", "Authentication pending, connection blocked"))
			}
			if !v.checked[p.ID].Peek() && required[p.ID] {
				status = append(status, a.tr("必需跳板", "Required jump"))
			}
			if p.JumpID != "" {
				status = append(status, a.tr("经由 ", "via ")+names[p.JumpID])
			}
			for _, q := range a.data.Profiles {
				if q.ID == p.ID || q.Group == group && q.Name == p.Name {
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
			if version := v.src.versions[p.ID]; version != "" {
				status = append(status, "Xshell "+version)
			}
			if _, ok := v.src.Auth[p.ID]; ok && !v.configOnly.Get() {
				status = append(status, a.tr("含认证数据", "Includes authentication data"))
			}
			label := fmt.Sprintf("%s · /%s · %s@%s:%d · %s · %s", p.Name, group, p.User, p.Host, p.Port, auth, strings.Join(status, ", "))
			ui.Checkbox(v.checked[p.ID], label).Tooltip(label).Style(s.Width(s.Fill))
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

func (a *app) batchImport(v *importView, problem *ui.Signal[message]) {
	ui.Text(func() string {
		n := 0
		for _, c := range v.batch {
			if c.Get() {
				n++
			}
		}
		return fmt.Sprintf(a.tr("仅修改下方勾选的 %d 项。更改账户或跳板会清空此前补充的凭据。", "Edit only the %d rows checked below. Changing account or jump clears previous secrets."), n)
	}).Style(s.Width(s.Fill))
	formField(a.tr("用户名", "User"), v.user).Placeholder(a.tr("留空不修改", "Leave unchanged"))
	unchanged := a.tr("不修改", "Unchanged")
	formRow(a.tr("认证", "Auth"), func() {
		ui.SelectNamed(v.method, []string{"", "password", "key", "agent", "interactive"}, func(x string) string {
			switch x {
			case "":
				return unchanged
			case "password":
				return a.tr("密码", "Password")
			case "key":
				return a.tr("私钥", "Private key")
			case "agent":
				return "SSH Agent"
			default:
				return a.tr("交互式", "Interactive")
			}
		}).Style(formControl(), s.Width(s.Fill))
	})
	ui.Dynamic(func() {
		method := v.method.Get()
		v.secret.Set("")
		if method == "key" {
			formField(a.tr("私钥", "Private key"), v.key, func() {
				formButton(a.tr("选择…", "Browse…"), func() { a.pickBackupPath(backupPath{}, v.key, problem) })
			})
		}
		if method == "key" || method == "password" {
			label := a.tr("密码", "Password")
			if method == "key" {
				label = a.tr("私钥口令", "Passphrase")
			}
			formField(label, v.secret).Password(true).Placeholder(a.tr("可选，保存到系统凭据库", "Optional, saved in OS vault"))
		}
	})
	jumps := []string{"", directImport}
	names := map[string]string{"": unchanged, directImport: a.tr("放弃原代理，明确改为直连", "Discard original proxy and connect directly")}
	for _, p := range v.src.Backup.Profiles {
		jumps = append(jumps, p.ID)
		names[p.ID] = p.Group + "/" + p.Name + " · " + p.Host
	}
	formRow(a.tr("跳板", "Jump"), func() {
		ui.SelectNamed(v.jump, jumps, func(id string) string { return names[id] }).Style(formControl(), s.Width(s.Fill))
	})
	formButton(a.tr("应用到下方勾选项", "Apply to checked rows below"), func() {
		if v.editBatch() != nil {
			problem.Set(failure(a.tr("检查所选范围、跳板和私钥路径", "Check selection, jump and key path")))
			return
		}
		problem.Set(message{text: a.tr("已更新预览", "Preview updated")})
	})
	a.importChecks(v.batch)
	ui.Dynamic(func() {
		v.revision.Get()
		for _, p := range v.src.Backup.Profiles {
			ui.Checkbox(v.batch[p.ID], fmt.Sprintf("%s/%s · %s@%s:%d · %s", p.Group, p.Name, p.User, p.Host, p.Port, p.Auth))
		}
	})
}
