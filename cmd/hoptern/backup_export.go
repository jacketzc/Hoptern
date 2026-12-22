package main

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/credential"
	"github.com/jacketzc/Hoptern/internal/profile"
)

type exportPlan struct {
	parts       profile.BackupParts
	ids, groups map[string]bool
	backup      profile.Backup
	jumps       []string
	err         error
}

func (p *exportPlan) valid() bool {
	if p == nil {
		return false
	}
	b := p.backup
	return p.err == nil && (len(b.Profiles)+len(b.Groups)+len(b.Mappings)+len(b.Favorites) > 0 || b.Preferences != nil)
}

// Dependencies belong to one dialog so an in-flight export never picks up
// another dialog's choices or callbacks.
type exportActions struct {
	run     func(func())
	project func(profile.BackupParts, map[string]bool, map[string]bool) (profile.Backup, []string, error)
	get     exportLookup
	readKey func(string) ([]byte, error)
	encode  func(archive.Payload, string) ([]byte, error)
	open    func(mygo.OpenDialogOptions) ([]string, error)
	save    func(mygo.SaveDialogOptions) (string, error)
}

type exportForm struct {
	*app
	actions      exportActions
	owner        *dialog
	ctx          context.Context
	cancel       context.CancelFunc
	data         profile.Data
	group        string
	fromFileMenu bool
	tree         *exportNode

	page                                               *ui.Signal[int]
	query, password, confirm                           *ui.Signal[string]
	profiles, favorites, mappings, prefs               *ui.Signal[bool]
	encrypted, passwords, phrases, keys, jumps, reveal *ui.Signal[bool]
	picked                                             map[string]string

	plan       *ui.Signal[*exportPlan]
	pending    *exportPlan
	problem    *ui.Signal[message]
	busy       *ui.Signal[bool]
	review     *ui.Signal[*exportCounts]
	ciphertext []byte
}

func (a *app) exportBackup() { a.exportSelection(nil, "") }

func (a *app) exportSelection(ids map[string]bool, group string) {
	a.newExportForm(ids, group).showExport()
}

func (f *exportForm) showExport() {
	f.owner = &dialog{form: true, ctx: f.ctx, build: f.build, cancel: f.close}
	f.show(f.owner)
	f.refresh()
}

func (f *exportForm) active() bool {
	return f.ctx.Err() == nil && f.modal.Peek() && len(f.dialogs) > 0 && f.dialogs[0] == f.owner
}

func (a *app) newExportForm(ids map[string]bool, group string) *exportForm {
	ctx, cancel := context.WithCancel(context.Background())
	f := &exportForm{
		app: a, ctx: ctx, cancel: cancel, data: a.data,
		actions: exportActions{
			run: a.jobs.Go, project: a.data.ExportSelected, get: credential.New().Get,
			readKey: archive.ReadKey, encode: archive.Encode, open: mygo.Dialog.Open, save: mygo.Dialog.Save,
		},
		group: group, fromFileMenu: ids == nil && group == "", tree: exportTree(a.data, ids, group),
		page: ui.NewSignal(0), query: ui.NewSignal(""), password: ui.NewSignal(""), confirm: ui.NewSignal(""),
		profiles: ui.NewSignal(true), favorites: ui.NewSignal(true), mappings: ui.NewSignal(true), prefs: ui.NewSignal(false),
		encrypted: ui.NewSignal(true), passwords: ui.NewSignal(false), phrases: ui.NewSignal(false),
		keys: ui.NewSignal(false), jumps: ui.NewSignal(false), reveal: ui.NewSignal(false),
		plan: ui.NewSignal[*exportPlan](nil), problem: ui.NewSignal(message{}), busy: ui.NewSignal(false), review: ui.NewSignal[*exportCounts](nil),
	}
	return f
}

func (f *exportForm) close() {
	f.cancel()
	f.pending = nil
	f.password.Set("")
	f.confirm.Set("")
	f.ciphertext = nil
	clear(f.picked)
}

func (f *exportForm) refresh() {
	f.resetConsent()
	p := &exportPlan{ids: map[string]bool{}, groups: map[string]bool{}}
	f.tree.selection(p.ids, p.groups)
	p.parts = profile.BackupParts{Profiles: f.profiles.Peek(), Favorites: f.favorites.Peek(), Mappings: f.mappings.Peek(), Preferences: f.prefs.Peek()}
	// Keep at most one validation in flight and coalesce edits into the most
	// recent snapshot. A previous plan must stop being exportable immediately.
	f.plan.Set(nil)
	running := f.pending != nil
	f.pending = p
	if !running {
		f.project(p)
	}
}

func (f *exportForm) project(p *exportPlan) {
	f.actions.run(func() {
		if f.ctx.Err() != nil {
			return
		}
		p.backup, p.jumps, p.err = f.actions.project(p.parts, p.ids, p.groups)
		f.post(func() {
			if f.ctx.Err() != nil {
				return
			}
			if f.pending != p {
				f.project(f.pending)
				return
			}
			f.pending = nil
			f.plan.Set(p)
		})
	})
}

func (f *exportForm) resetConsent() {
	// Consent never carries over to another selection or to plain JSON.
	f.passwords.Set(false)
	f.phrases.Set(false)
	f.keys.Set(false)
	f.jumps.Set(false)
	f.picked = map[string]string{}
	if !f.encrypted.Peek() {
		f.password.Set("")
		f.confirm.Set("")
		f.reveal.Set(false)
	}
	f.problem.Set(message{})
}

func (f *exportForm) summary() string {
	p := f.plan.Get()
	if p == nil {
		return f.tr("正在校验导出范围…", "Checking selection…")
	}
	if !p.valid() {
		return f.tr("请选择非空项目并检查引用", "Choose non-empty items and check references")
	}
	b := p.backup
	return fmt.Sprintf(f.tr("连接 %d（含自动跳板 %d） · 分组 %d · 收藏 %d · 映射 %d · 引用 %d", "Connections %d (auto jumps %d) · Groups %d · Favorites %d · Mappings %d · References %d"), len(b.Profiles), len(p.jumps), len(b.Groups), len(b.Favorites), len(b.Mappings), len(b.References))
}

func exportHint(text string) {
	ui.Text(text).Style(s.TextColor(formHint), s.Width(s.Fill), s.NoShrink(true))
}

func (f *exportForm) build() {
	title := f.tr("导出配置", "Export configuration")
	ui.Dynamic(func() {
		if f.busy.Get() {
			ui.Column().Style(s.Padding(24), s.Grow(1)).Children(func() { ui.Text(f.tr("正在处理…", "Working…")) })
			formFooter(f.cancelButton)
			return
		}
		if counts := f.review.Get(); counts != nil {
			page := ui.NewSignal(0)
			f.formHeader(title, "upload", page, f.tr("导出摘要", "Export summary"))
			f.reviewPage(page, *counts)
			return
		}
		f.formHeader(title, "upload", f.page, f.tr("范围与内容", "Scope and contents"), f.tr("安全与密码", "Security and password"))
		formPages(f.page, func(page int) {
			if page == 0 {
				f.scopePage()
			} else {
				ui.DynamicOn(f.plan.Get, func(p *exportPlan) {
					if p != nil {
						f.securityPage(p)
					}
				})
			}
		})
		ui.Text(f.summary).Style(s.PaddingX(formInset()), s.PaddingY(6), s.TextColor(formHint), s.Width(s.Fill), s.NoShrink(true))
		formFooter(func() {
			formMessage(f.problem)
			f.cancelButton()
			ui.Dynamic(func() {
				if f.page.Get() == 0 {
					primaryAction(f.tr("下一步", "Next")).OnClick(func() { f.page.Set(1) })
				} else {
					primaryAction(f.tr("查看摘要", "Review")).Disabled(func() bool { return f.plan.Get() == nil }).OnClick(f.prepare)
				}
			})
		})
	})
}

func (f *exportForm) scopePage() {
	ui.Row().Style(s.Wrap(true), s.Gap(12), s.NoShrink(true)).Children(func() {
		ui.Checkbox(f.profiles, f.tr("SSH 连接及分组", "SSH profiles and groups")).OnChange(f.refresh)
		ui.Checkbox(f.favorites, f.tr("收藏", "Favorites")).OnChange(f.refresh)
		ui.Checkbox(f.mappings, f.tr("端口映射", "Port mappings")).OnChange(f.refresh)
		ui.Checkbox(f.prefs, f.tr("偏好设置（含本地程序和参数）", "Preferences including programs and arguments")).OnChange(f.refresh)
	})
	formField(f.tr("搜索", "Search"), f.query, func() {
		for _, on := range []bool{true, false} {
			label, value := f.tr("取消全选", "Clear all"), ui.CheckOff
			if on {
				label, value = f.tr("全选", "Select all"), ui.CheckOn
			}
			formButton(label, func() {
				f.tree.selectMatching(strings.ToLower(f.query.Peek()), value)
				f.refresh()
			})
		}
	}).Placeholder(f.tr("名称、地址或用户名", "Name, address or username"))
	exportHint(f.tr("筛选时仅更改匹配项，隐藏的选择会保留。", "While filtering, only matches change. Hidden selections are retained."))
	ui.Column().Style(s.Width(s.Fill), s.Height(235), s.NoShrink(true), s.Overflow(s.Scroll), s.BorderWidth(1), s.BorderColor(formEdge), s.Radius(5), s.Padding(8), s.Gap(5)).Children(func() {
		ui.DynamicOn(f.query.Get, func(q string) {
			q = strings.ToLower(q)
			var draw func(*exportNode, int)
			draw = func(parent *exportNode, depth int) {
				for _, n := range parent.children {
					if !n.matches(q) {
						continue
					}
					ui.Row().Style(s.PaddingLeft(min(depth, 12)*14), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						if n.id == "" {
							icon("folder", 16)
						}
						ui.CheckboxState(n.state, n.label).Tooltip(n.group + " · " + n.label).OnChange(func() {
							n.toggleGroup(q)
							f.refresh()
						})
					})
					draw(n, depth+1)
				}
			}
			draw(f.tree, 0)
		})
	})
}

func (f *exportForm) showJumps(p *exportPlan) {
	if len(p.jumps) == 0 {
		return
	}
	ui.Text(f.tr("自动加入的跳板机", "Required jump hosts")).Style(s.FontWeight(s.Semibold))
	required := make(map[string]bool, len(p.jumps))
	for _, id := range p.jumps {
		required[id] = true
	}
	for _, host := range f.data.Profiles {
		if required[host.ID] {
			exportHint(host.Group + " / " + host.Name + " · " + endpoint(host))
		}
	}
}

func (f *exportForm) securityPage(p *exportPlan) {
	f.showJumps(p)
	ui.Checkbox(f.encrypted, f.tr("加密备份 (.hoptern)", "Encrypt backup (.hoptern)")).OnChange(f.resetConsent)
	disabled := func() bool { return !f.encrypted.Get() || p.err != nil || len(p.backup.Profiles) == 0 }
	ui.Row().Style(s.Wrap(true), s.Gap(12), s.NoShrink(true)).Children(func() {
		ui.Checkbox(f.passwords, f.tr("已保存的密码", "Saved passwords")).Disabled(disabled)
		ui.Checkbox(f.keys, f.tr("私钥内容", "Private keys")).Disabled(disabled).OnChange(func() { clear(f.picked) })
		ui.Checkbox(f.phrases, f.tr("已保存的私钥口令", "Saved key passphrases")).Disabled(disabled)
	})
	if len(p.jumps) > 0 {
		ui.Checkbox(f.jumps, f.tr("将以上授权也用于自动加入的跳板机", "Include the chosen secrets for required jump hosts too")).Disabled(disabled).OnChange(func() { clear(f.picked) })
	}
	ui.Dynamic(func() {
		if !f.encrypted.Get() {
			exportHint(f.tr("普通 JSON 未加密，可能包含敏感的地址、路径及参数，不含密码、私钥内容、口令或凭据库引用。", "Plain JSON may expose addresses, paths and arguments. Passwords, private key contents, passphrases and vault references are excluded."))
			return
		}
		exportHint(f.tr("备份密码至少 12 个字符，保留空格。遗失后无法恢复。", "Use at least 12 characters. Spaces count. A lost backup password cannot be recovered."))
		hidden := func() bool { return !f.reveal.Get() }
		formField(f.tr("备份密码", "Password"), f.password).Password(hidden)
		formField(f.tr("确认密码", "Confirm"), f.confirm).Password(hidden)
		ui.Checkbox(f.reveal, f.tr("显示密码", "Show password"))
	})
	ui.Dynamic(func() {
		if !f.keys.Get() {
			return
		}
		if f.phrases.Get() {
			exportHint(f.tr("私钥和口令由同一个备份密码保护。", "The same backup password protects both keys and passphrases."))
		}
		exportHint(f.tr("请逐一重新选择对应的私钥文件。未确认的路径不会被读取。", "Reselect each matching private key file. Unconfirmed paths will not be read."))
		seen := map[string]bool{}
		for _, source := range exportSources(f.data, p.backup, p.ids, p.jumps, f.jumps.Get()) {
			path := source.KeyPath
			if source.Method() != "key" || seen[path] {
				continue
			}
			seen[path] = true
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(path).Tooltip(path).Style(s.SingleLine(true), s.MinWidth(0), s.Grow(1))
				label := f.tr("重新选择…", "Reselect…")
				if f.picked[path] != "" {
					label = f.tr("已确认 · 更改…", "Confirmed · Change…")
				}
				formButton(label, func() { f.pick(path) })
			})
		}
	})
}

func (f *exportForm) pick(path string) {
	if f.busy.Peek() || !f.active() {
		return
	}
	opts := mygo.OpenDialogOptions{Parent: f.w, Title: f.tr("重新选择对应的私钥文件", "Reselect the matching private key"), ShowHiddenFiles: true}
	f.busy.Set(true)
	delete(f.picked, path)
	f.actions.run(func() {
		if f.ctx.Err() != nil {
			return
		}
		files, err := f.actions.open(opts)
		f.post(func() {
			if !f.active() {
				return
			}
			f.busy.Set(false)
			f.problem.Set(message{})
			if err != nil || len(files) > 0 && !selectedKey(path, files[0]) {
				f.problem.Set(failure(f.tr("请重新选择相同路径的私钥文件", "Select the private key at the same path")))
			} else if len(files) == 1 {
				f.picked[path] = files[0]
			}
		})
	})
}

func (f *exportForm) prepare() {
	p := f.plan.Peek()
	if f.busy.Peek() || !f.active() || p == nil {
		return
	}
	if !p.valid() {
		f.problem.Set(failure(f.tr("请检查导出范围和引用", "Check the scope and references")))
		return
	}
	f.problem.Set(message{})
	if !f.encrypted.Peek() {
		f.review.Set(&exportCounts{})
		return
	}
	password := f.password.Peek()
	if !validExportPassword(password, f.confirm.Peek()) {
		f.problem.Set(failure(f.tr("密码须一致且至少 12 个字符", "Enter matching passwords of at least 12 characters")))
		return
	}
	opts := exportConsent{passwords: f.passwords.Peek(), phrases: f.phrases.Peek(), keys: f.keys.Peek(), jumps: f.jumps.Peek(), picked: maps.Clone(f.picked)}
	f.busy.Set(true)
	f.ciphertext = nil
	f.actions.run(func() {
		sources := exportSources(f.data, p.backup, p.ids, p.jumps, opts.jumps)
		payload, counts, err := gatherExport(f.ctx, f.data, p.backup, sources, opts, f.actions.get, f.actions.readKey)
		var raw []byte
		if err == nil && f.ctx.Err() == nil {
			raw, err = f.actions.encode(payload, password)
		}
		clearExportSecrets(payload)
		f.post(func() {
			if !f.active() {
				return
			}
			f.busy.Set(false)
			if err != nil {
				f.review.Set(nil)
				if err == errExportLimit {
					f.problem.Set(failure(f.tr("超出备份限制，请减少连接、凭据或私钥", "Archive limit exceeded. Select fewer connections, credentials or keys.")))
					return
				}
				f.problem.Set(failure(f.tr("加密失败，请检查内容和大小", "Encryption failed. Check contents and size.")))
				return
			}
			f.ciphertext = raw
			f.review.Set(&counts)
		})
	})
}

func (f *exportForm) reviewPage(page *ui.Signal[int], counts exportCounts) {
	p := f.plan.Peek()
	unavailable := counts.missing+counts.failed > 0
	formPages(page, func(int) {
		ui.Text(f.summary()).Style(s.Width(s.Fill))
		if p.backup.Preferences != nil {
			exportHint(f.tr("包含偏好设置和本地程序参数", "Includes preferences and local program arguments"))
		}
		f.showJumps(p)
		if !f.encrypted.Peek() {
			exportHint(f.tr("普通 JSON 未加密，请检查地址、路径和参数。", "Unencrypted JSON. Check addresses, paths and arguments."))
			return
		}
		ui.Text(fmt.Sprintf(f.tr("已包含密码 %d · 私钥文件 %d · 私钥口令 %d", "Included passwords %d · Unique keys %d · Passphrases %d"), counts.passwords, counts.keys, counts.phrases)).Style(s.Width(s.Fill))
		ui.Text(fmt.Sprintf(f.tr("缺失或未确认 %d · 读取失败 %d", "Missing or unconfirmed %d · Failed reads %d"), counts.missing, counts.failed)).Style(s.Width(s.Fill))
		if unavailable {
			exportHint(f.tr("请返回重选私钥、解锁凭据库后重试，或明确排除以上不可用项目。", "Go back to reselect keys, retry after unlocking the vault, or exclude unavailable items."))
		}
	})
	formFooter(func() {
		formMessage(f.problem)
		f.cancelButton()
		formButton(f.tr("返回", "Back"), func() { f.ciphertext = nil; f.review.Set(nil); f.problem.Set(message{}) })
		label := f.tr("另存为…", "Save as…")
		if unavailable {
			formButton(f.tr("重试", "Retry"), f.prepare)
			label = f.tr("排除不可用项并保存…", "Exclude unavailable and save…")
		}
		primaryAction(label).OnClick(f.saveAs)
	})
}

func (f *exportForm) saveAs() {
	if f.busy.Peek() || !f.active() || f.review.Peek() == nil {
		return
	}
	p := f.plan.Peek()
	encrypted := f.encrypted.Peek()
	filters := []mygo.FileFilter{{Name: "Hoptern JSON", Extensions: []string{"json"}}}
	if encrypted {
		filters = []mygo.FileFilter{{Name: "Hoptern", Extensions: []string{"hoptern"}}}
	}
	all := f.fromFileMenu && len(p.ids) == len(f.data.Profiles) && len(p.groups) == len(f.data.Groups)
	name := exportFilename(f.data, p.ids, p.groups, f.group, all || f.prefs.Peek(), encrypted, time.Now())
	opts := mygo.SaveDialogOptions{Parent: f.w, Title: f.tr("导出配置", "Export configuration"), DefaultPath: name, Filters: filters, CreateDirectories: true}
	f.busy.Set(true)
	f.actions.run(func() {
		if f.ctx.Err() != nil {
			return
		}
		file, err := f.actions.save(opts)
		f.post(func() {
			if !f.active() {
				return
			}
			if err != nil || file == "" {
				f.busy.Set(false)
				if err != nil {
					f.problem.Set(failure(f.tr("无法选择保存位置", "Cannot choose destination")))
				}
				return
			}
			// Only the final atomic write is non-cancellable.
			roots := []string{f.dir, f.storageDir()}
			raw := f.ciphertext
			f.close()
			f.finish()
			a := f.app
			f.actions.run(func() {
				var err error
				if encrypted {
					err = saveEncrypted(file, raw, roots...)
				} else {
					err = saveBackup(file, p.backup, roots...)
				}
				a.post(func() {
					if err != nil {
						a.notice.Set(failure(a.tr("无法导出，请检查内容及保存位置", "Export failed. Check contents and destination.")))
						return
					}
					a.notice.Set(message{a.tr("已导出配置", "Configuration exported"), passed})
				})
			})
		})
	})
}
