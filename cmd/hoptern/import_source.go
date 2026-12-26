package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/xshell"
)

type xshellPreview struct {
	version          string
	evidence         xshell.AuthEvidence
	hasRouteSettings bool
	keyLabel         xshell.KeyLabel
	archive          int
}

type importSource struct {
	archive.Payload
	xshell      bool
	tabby       *tabbyPreview
	sourceName  string
	xshellRows  map[string]xshellPreview
	privateKeys int
	failed      []string
}

func fromXshell(records []xshell.Record) importSource {
	src := importSource{xshell: true, xshellRows: map[string]xshellPreview{}}
	src.Backup.Version = 1
	for _, r := range records {
		p := r.Profile
		if r.Problem != "" {
			src.failed = append(src.failed, r.Problem)
			continue
		}
		// Show discarded route settings before import. Leave JumpID and
		// RoutePending unset so even incomplete sessions start on Direct.
		src.xshellRows[p.ID] = xshellPreview{
			version: r.Version, evidence: r.Evidence, hasRouteSettings: r.HasRouteSettings,
			keyLabel: r.KeyLabel, archive: r.Archive,
		}
		row := profile.BackupProfile{
			ID: p.ID, Name: p.Name, Group: p.Group, Host: p.Host, User: p.User, Port: p.Port,
			Auth: p.Auth, AuthHint: p.AuthHint, Keepalive: p.Keepalive, Timeout: p.Timeout,
		}
		// Open the editor once for password and key logins so the user
		// can opt into the vault. No secret comes from the source.
		if r.NeedsAuth || p.User == "" || p.Auth == "" || p.Auth == "key" || p.Auth == "password" {
			row.Auth = "pending"
			if p.Auth != "pending" {
				row.AuthHint = p.Auth
			}
		}
		src.Backup.Profiles = append(src.Backup.Profiles, row)
	}
	return src
}

func (a *app) importBackup() {
	a.chooseImportSource(mygo.Dialog.Open)
}

func (a *app) chooseImportSource(open func(mygo.OpenDialogOptions) ([]string, error)) {
	a.showImportSource(open, "")
}

func (a *app) showImportSource(open func(mygo.OpenDialogOptions) ([]string, error), tabbyProblem string) {
	// Overlapping tree drops can fail while the chooser is open or queued.
	// Update its inline message without rebuilding the focused controls.
	if tabbyProblem != "" {
		for _, d := range a.dialogs {
			if d.tabbyProblem != nil {
				d.tabbyProblem.Set(tabbyProblem)
				return
			}
		}
	}
	page := ui.NewSignal(0)
	owner := &dialog{form: true, compact: true, tabbyProblem: ui.NewSignal(tabbyProblem)}
	owner.build = func() {
		a.formHeader(a.tr("导入", "Import"), "download", page, a.tr("选择来源", "Choose source"))
		formPages(page, func(int) {
			ui.Text(a.tr("也可拖入连接树。Xshell 和 Tabby 仅导入 SSH 连接信息。", "You can also drop files onto Connections. Xshell and Tabby import SSH settings only.")).Style(s.Width(s.Fill))
			pick := func(opts mygo.OpenDialogOptions) {
				opts.Parent = a.w
				a.finish()
				a.jobs.Go(func() {
					names, err := open(opts)
					a.post(func() {
						if err != nil {
							a.badImport()
							return
						}
						a.importFiles(names)
					})
				})
			}
			formButton(a.tr("选择 Hoptern 备份（.hoptern、.json）…", "Choose a Hoptern backup (.hoptern, .json)…"), func() {
				pick(mygo.OpenDialogOptions{
					Title:   a.tr("选择 Hoptern 备份", "Select a Hoptern backup"),
					Filters: []mygo.FileFilter{{Name: "Hoptern", Extensions: []string{"hoptern", "json"}}},
				})
			})
			formButton(a.tr("选择 Xshell 文件（.xts、.xsh）…", "Choose Xshell files (.xts, .xsh)…"), func() {
				pick(mygo.OpenDialogOptions{
					Title:    a.tr("选择 Xshell 导出包或会话文件", "Select Xshell exports or session files"),
					Multiple: true,
					Filters:  []mygo.FileFilter{{Name: "Xshell", Extensions: []string{"xts", "xsh"}}},
				})
			})
			formButton(a.tr("选择 Xshell 会话目录…", "Choose Xshell Sessions folder…"), func() {
				pick(mygo.OpenDialogOptions{Title: a.tr("选择 Xshell 会话目录", "Select an Xshell Sessions folder"), Directory: true})
			})
			a.tabbySources(owner, open)
		})
		formFooter(a.cancelButton)
	}
	a.show(owner)
}

func (a *app) badImport() {
	a.notice.Set(failure(a.tr("文件无效或无法读取。Xshell 请改选 .xsh 或 Sessions 目录。", "Invalid or unreadable file. For Xshell, try .xsh files or a Sessions folder.")))
}

func (a *app) importFiles(paths []string) {
	if a.closing || a.writing || len(paths) == 0 {
		return
	}
	names := slices.Clone(paths)
	for _, name := range names {
		if !filepath.IsAbs(name) {
			a.badImport()
			return
		}
	}
	ext := strings.ToLower(filepath.Ext(names[0]))
	dropBatch := a.tabbyDropBatch
	a.jobs.Go(func() {
		var src importSource
		var err error
		switch {
		case len(names) == 1 && ext == ".hoptern":
			raw, e := readBounded(names[0], archive.Limit)
			if e == nil {
				a.post(func() { a.unlockBackup(raw) })
				return
			}
			err = e
		case len(names) == 1 && ext == ".json":
			src.Backup, err = readBackup(names[0])
		case len(names) == 1 && (ext == ".yaml" || ext == ".yml"):
			src, err = readTabby(names[0])
			if err != nil {
				// Only failures belong to the chooser. Valid drops have independent previews.
				a.post(func() {
					if dropBatch == a.tabbyDropBatch {
						a.showImportSource(mygo.Dialog.Open, a.tabbyError(err))
					}
				})
				return
			}
		default:
			rows, count, e := xshell.ReadPreview(names)
			src, err = fromXshell(rows), e
			src.privateKeys = count
			if len(names) == 1 {
				src.sourceName = filepath.Base(names[0])
			}
		}
		if err != nil {
			a.post(a.badImport)
			return
		}
		missing := missingPaths(src.Backup)
		a.post(func() {
			if !a.closing {
				a.previewImport(src, missing)
			}
		})
	})
}

func (a *app) unlockBackup(raw []byte) {
	page, password, visible := ui.NewSignal(0), ui.NewSignal(""), ui.NewSignal(false)
	problem := ui.NewSignal(message{})
	owner := &dialog{form: true, compact: true}
	busy := false
	owner.build = func() {
		a.formHeader(a.tr("解密备份", "Unlock backup"), "download", page, "Hoptern")
		formPages(page, func(int) {
			ui.Dynamic(func() { formField(a.tr("备份密码", "Password"), password).Password(!visible.Get()) })
			ui.Checkbox(visible, a.tr("显示密码", "Show password"))
		})
		formFooter(func() {
			formMessage(problem)
			a.cancelButton()
			primaryAction(a.tr("解密", "Unlock")).OnClick(func() {
				if busy {
					return
				}
				busy = true
				pass := password.Peek()
				password.Set("")
				problem.Set(message{text: a.tr("正在校验…", "Verifying…")})
				a.jobs.Go(func() {
					p, err := archive.Decode(raw, pass)
					var missing []backupPath
					if err == nil {
						missing = missingPaths(p.Backup)
					}
					a.post(func() {
						busy = false
						if a.closing || !a.modal.Peek() || len(a.dialogs) == 0 || a.dialogs[0] != owner {
							return
						}
						if err != nil {
							problem.Set(failure(a.tr("密码错误、备份损坏或不受支持", "Incorrect password, damaged or unsupported backup")))
							return
						}
						a.previewImport(importSource{Payload: p}, missing)
						a.finish()
					})
				})
			})
		})
	}
	a.show(owner)
}

func (a *app) importAuthSummary(r importCredentials, secrets, keys int) string {
	if !r.hasAuth {
		return ""
	}
	return fmt.Sprintf(a.tr(" · 密码或口令 %d · 私钥关联 %d", " · Passwords or passphrases %d · Key links %d"), secrets, keys)
}

func (a *app) importResult(plan profile.ImportPlan, r importCredentials, secrets, keys int) {
	skipped, pending := max(0, r.total-len(plan.IDs)), 0
	for src, id := range plan.IDs {
		if plan.Skipped[src] {
			skipped++
			continue
		}
		if p, ok := plan.Data.Find(id); ok && p.Method() == "pending" {
			pending++
		}
	}
	if r.xshell || r.tabby != nil {
		result := fmt.Sprintf(a.tr("已导入 %d 个会话 · 跳过 %d · 失败 %d", "Imported %d · Skipped %d · Failed %d"), r.total-skipped, skipped, r.failed)
		if r.tabby != nil {
			result = a.tabbyReport(r.tabby, r.total-skipped, r.total-len(plan.IDs), len(plan.Skipped))
		}
		if pending > 0 {
			result += fmt.Sprintf(a.tr("\n%d 个会话待补充。双击连接或选择“编辑”，补齐信息后再连接。", "\nSetup needed for %d. Double-click a session or choose Edit to finish before connecting."), pending)
		}
		a.show(&dialog{build: func() {
			ui.Text(result).Style(s.Width(s.Fill))
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				primaryAction(a.tr("完成", "Done")).OnClick(a.finish)
			})
		}})
		return
	}
	auth := a.importAuthSummary(r, secrets, keys)
	if skipped+pending+r.failed == 0 {
		a.notice.Set(message{a.tr("配置已导入", "Configuration imported") + auth, passed})
		return
	}
	a.ask(fmt.Sprintf(a.tr("已写入连接 %d（待补 %d） · 跳过 %d · 失败 %d", "Profiles saved %d (pending %d) · Skipped %d · Failed %d"), r.total-skipped, pending, skipped, r.failed)+auth, a.tr("知道了", "OK"), func() {}, nil)
}
