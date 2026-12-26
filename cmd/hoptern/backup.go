package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/storage"
)

var backupFilter = []mygo.FileFilter{{Name: "Hoptern JSON", Extensions: []string{"json"}}}

const backupLimit = 16 << 20

func checkDestination(name string, roots ...string) error {
	// The save dialog must not turn an export into an edit of the live stores.
	dir, err := filepath.EvalSymlinks(filepath.Dir(name))
	if err != nil {
		return err
	}
	for _, root := range roots {
		base, err := filepath.EvalSymlinks(root)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(base, dir); err == nil && filepath.IsLocal(rel) {
			return profile.Invalid
		}
	}
	return nil
}

func saveEncrypted(name string, raw []byte, roots ...string) error {
	if err := checkDestination(name, roots...); err != nil {
		return err
	}
	if len(raw) == 0 || len(raw) > archive.Limit {
		return profile.Invalid
	}
	return storage.Write(name, raw)
}

func saveBackup(name string, b profile.Backup, roots ...string) error {
	if err := checkDestination(name, roots...); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil || len(raw) >= backupLimit {
		return profile.Invalid
	}
	if _, err = profile.DecodeBackup(raw); err != nil {
		return err
	}
	return storage.Write(name, append(raw, '\n'))
}

func readBackup(name string) (profile.Backup, error) {
	raw, err := readBounded(name, backupLimit)
	if err != nil {
		return profile.Backup{}, err
	}
	return profile.DecodeBackup(raw)
}

func readBounded(name string, limit int64) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, profile.Invalid
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, profile.Invalid
	}
	return raw, nil
}

// Always keep missing and foreign absolute paths editable. Never resolve them
// against the current working directory or probe network shares from JSON.
type backupPath struct {
	name      string
	directory bool
}

func (b backupPath) exists() bool {
	if !filepath.IsAbs(b.name) || strings.HasPrefix(b.name, `\\`) || strings.HasPrefix(b.name, "//") {
		return false
	}
	info, err := os.Stat(b.name)
	return err == nil && (b.directory && info.IsDir() || !b.directory && info.Mode().IsRegular())
}

func visitPaths(b profile.Backup, visit func(*string, bool)) {
	for i := range b.Profiles {
		visit(&b.Profiles[i].KeyPath, false)
	}
	if p := b.Preferences; p != nil {
		visit(&p.LocalShell, false)
		visit(&p.Editor, false)
		visit(&p.LocalDir, true)
		visit(&p.FileLocalDir, true)
	}
}

func missingPaths(b profile.Backup) []backupPath {
	var list []backupPath
	seen := map[backupPath]bool{}
	visitPaths(b, func(v *string, dir bool) {
		key := backupPath{*v, dir}
		if *v != "" && !seen[key] && !key.exists() {
			list = append(list, key)
		}
		seen[key] = true
	})
	return list
}

func replacePaths(b profile.Backup, replacements map[backupPath]string) (profile.Backup, error) {
	b.Profiles = slices.Clone(b.Profiles)
	if b.Preferences != nil {
		p := *b.Preferences
		b.Preferences = &p
	}
	var err error
	visitPaths(b, func(v *string, dir bool) {
		if next, ok := replacements[backupPath{*v, dir}]; ok && next != *v {
			if !(backupPath{next, dir}).exists() {
				err = profile.Invalid
				return
			}
			*v = next
		}
	})
	return b, err
}

func (a *app) reviewBackup(b profile.Backup, _ profile.BackupSummary, missing []backupPath) {
	a.previewImport(importSource{Payload: archive.Payload{Backup: b}}, missing)
}

func (a *app) previewImport(src importSource, missing []backupPath) {
	a.previewWithPicker(src, missing, mygo.Dialog.Open)
}

func (a *app) previewWithPicker(src importSource, missing []backupPath, pickKeys func(mygo.OpenDialogOptions) ([]string, error)) {
	b := src.Backup
	source := src.sessionSource()
	if source != "" && len(b.Profiles) == 0 {
		page := ui.NewSignal(0)
		a.show(&dialog{form: true, compact: true, build: func() {
			a.formHeader(a.tr("导入配置", "Import configuration"), "download", page, source)
			formPages(page, func(int) {
				ui.Text(a.tr("没有可导入的 SSH 会话。请检查导出内容或改选其他会话文件。", "No importable SSH sessions. Check the export or select other session files.")).Style(s.Width(s.Fill))
				a.importFailures(src.failed)
				if src.tabby != nil {
					ui.Text(a.tabbyReport(src.tabby, 0, 0, 0)).Style(s.Width(s.Fill))
				}
			})
			formFooter(func() { formButton(a.tr("关闭", "Close"), a.cancelForm) })
		}})
		return
	}
	view := newImportView(src)
	base := a.data
	page, problem := ui.NewSignal(0), ui.NewSignal(message{})
	policies := []string{a.tr("跳过", "Skip"), a.tr("重命名副本", "Rename copies"), a.tr("覆盖", "Overwrite")}
	policy := ui.NewSignal(policies[0])
	trust, overwrite := ui.NewSignal(false), ui.NewSignal(false)
	usePrefs := ui.NewSignal(b.Preferences != nil)
	fields := map[backupPath]*ui.Signal[string]{}
	for _, p := range missing {
		fields[p] = ui.NewSignal(p.name)
	}
	labels := []string{a.tr("合并预览", "Merge preview")}
	if len(missing) > 0 {
		labels = append(labels, a.tr("重选路径", "Replace paths"))
	}
	if source != "" {
		labels[0] = source + a.tr(" 会话", " sessions")
	}
	a.show(&dialog{form: true, build: func() {
		a.formHeader(a.tr("导入配置", "Import configuration"), "download", page, labels...)
		formPages(page, func(n int) {
			if n == 1 && len(missing) > 0 {
				ui.Text(a.tr("输入本机绝对路径，也可保留原值，稍后在连接或设置中修改。", "Enter a local absolute path or leave unchanged and update later in the editor or preferences.")).Style(s.TextColor(formHint), s.Width(s.Fill))
				for _, p := range missing {
					ui.Text(p.name).Tooltip(p.name).Style(s.Width(s.Fill), s.SingleLine(true))
					label := a.tr("文件", "File")
					if p.directory {
						label = a.tr("目录", "Folder")
					}
					formField(label, fields[p], func() {
						formButton(a.tr("选择…", "Browse…"), func() { a.pickLocalPath(p.directory, fields[p], problem) })
					}).Label(p.name)
				}
				return
			}
			a.importRows(view, policy, policies, pickKeys)
			if source == "" {
				ui.Text(a.tr("导入后不会连接。导入的映射不自动启动。", "Import opens no connections. Imported mappings have automatic start disabled.")).Style(s.TextColor(formHint), s.Width(s.Fill))
			}
			formRow(a.tr("重复项", "Duplicates"), func() { ui.Select(policy, policies).Style(formControl(), s.Width(s.Fill)) })
			ui.Dynamic(func() {
				if policy.Get() == policies[2] {
					if len(src.Auth) > 0 {
						ui.Checkbox(view.replaceSecrets, a.tr("同时覆盖已有连接的凭据和私钥", "Also replace credentials and keys on existing profiles"))
					}
					confirm := a.tr("确认覆盖重复项。身份变更将解除原凭据绑定。", "Overwrite duplicates and retire credentials if identity changes.")
					if src.tabby != nil {
						confirm = a.tr("确认覆盖重复项并移除原跳板。未标记复核的会话将直连。身份、路由或私钥路径变化（包括留空）将移除原凭据。", "Overwrite duplicates and remove saved jumps. Sessions without a route warning will use Direct. Changing identity, route or key path (including clearing it) removes saved credentials.")
					}
					if src.xshell {
						confirm = a.tr("确认覆盖重复项并改为直连，移除原跳板设置。登录身份相同会保留已确认的认证设置。身份、路由或私钥路径变化（包括留空）将移除原凭据。", "Overwrite duplicates and switch to Direct, removing saved jump settings. Keep confirmed logins for identical identities. Changing the identity, route or key path (including clearing it) removes saved credentials.")
					}
					ui.Checkbox(overwrite, confirm).Style(s.Width(s.Fill))
				}
			})
			ui.Dynamic(func() {
				required := view.required.Get()
				if required.listeners != "" {
					ui.Text(required.listeners).Style(s.Width(s.Fill))
					ui.Checkbox(view.expose, a.tr("允许以上地址启动时对其他设备开放", "Allow these listeners to be reachable by other devices when started"))
				}
				if required.keySources != "" {
					ui.Checkbox(view.keyConsent, a.tr("我了解未加口令的私钥恢复后仅由本机文件权限保护", "I understand that unencrypted keys will rely on local file permissions"))
				}
			})
			if p := b.Preferences; p != nil {
				ui.Checkbox(usePrefs, a.tr("替换本机偏好设置", "Replace local preferences"))
				ui.Dynamic(func() {
					if !usePrefs.Get() {
						return
					}
					args, _ := json.Marshal(p.LocalArgs)
					ui.Text(func() string {
						local := func(name string) string {
							if input := fields[backupPath{name, false}]; input != nil {
								return input.Get()
							}
							return name
						}
						return fmt.Sprintf(a.tr("程序 %q · 参数 %s · 编辑器 %q", "Program %q · Arguments %s · Editor %q"), local(p.LocalShell), args, local(p.Editor))
					}).Style(s.Width(s.Fill), s.TextColor(formHint))
					ui.Checkbox(trust, a.tr("我信任此备份中的本地程序、参数和设置", "I trust the programs, arguments and settings in this backup"))
				})
			}
		})
		formFooter(func() {
			formMessage(problem)
			a.cancelButton()
			primaryAction(a.tr("导入", "Import")).Disabled(view.pickingKeys.Get).OnClick(func() {
				if view.pickingKeys.Peek() {
					return
				}
				mode := profile.DuplicatePolicy(slices.Index(policies, policy.Peek()))
				if mode == profile.Overwrite && !overwrite.Peek() || usePrefs.Peek() && !trust.Peek() {
					problem.Set(failure(a.tr("请先确认上方选项", "Confirm the options above first")))
					return
				}
				if !sameImportBase(base, a.data) {
					problem.Set(failure(a.tr("配置已变化，请重新预览", "Configuration changed. Reopen preview.")))
					return
				}
				candidate := view.snapshot()
				if source != "" && len(candidate.ids) == 0 {
					problem.Set(failure(fmt.Sprintf(a.tr("请至少勾选一个 %s 会话", "Select at least one %s session"), source)))
					return
				}
				if !usePrefs.Peek() {
					candidate.backup.Preferences = nil
				}
				paths := map[backupPath]string{}
				for key, input := range fields {
					paths[key] = input.Peek()
				}
				a.applyBackup(candidate, mode, paths, problem, view.request())
			})
		})
	}})
}

func (a *app) pickLocalPath(directory bool, field *ui.Signal[string], problem *ui.Signal[message]) {
	owner := a.dialogs[0]
	opts := mygo.OpenDialogOptions{Parent: a.w, Title: a.tr("选择本机路径", "Choose a local path"), Directory: directory, ShowHiddenFiles: true}
	go func() {
		names, err := mygo.Dialog.Open(opts)
		a.post(func() {
			if !a.modal.Peek() || len(a.dialogs) == 0 || a.dialogs[0] != owner || a.writing {
				return
			}
			if err != nil {
				problem.Set(failure(a.tr("无法打开选择器，请输入路径", "Picker unavailable. Enter the path manually.")))
				return
			}
			if len(names) == 1 {
				field.Set(names[0])
				problem.Set(message{})
			}
		})
	}()
}

func validateImport(d profile.Data) error {
	if editor := d.Settings.Editor; editor != "" && !storage.ForeignPath(editor) && !validEditor(editor) {
		return profile.Invalid
	}
	if err := validateSettingsKeys(d.Settings); err != nil {
		return err
	}
	for id, raw := range d.Settings.Keys {
		// A Windows shortcut may be present in a backup opened on Linux.
		if id != "gitBash" && !slices.ContainsFunc(allCommands, func(c command) bool { return c.id == id }) {
			return profile.Invalid
		}
		if _, err := ui.ParseKeyShortcut(raw); err != nil {
			return err
		}
	}
	if err := remote.Validate(destination(d, profile.Profile{Host: "fixture.invalid", User: "test", Port: 22})); err != nil {
		return err
	}
	for _, p := range d.Profiles {
		target := destination(d, p)
		// Validate algorithms without requiring a native key until connection.
		for _, key := range []*string{&target.KeyPath, &target.Jump.KeyPath} {
			if storage.ForeignPath(*key) {
				*key = filepath.Join(os.TempDir(), "unresolved")
			}
		}
		// A pending profile may be saved but remote.Validate still blocks any
		// real connection until the user chooses a method in the editor.
		validateDraft := func(auth, user *string) {
			if *auth == "pending" {
				*auth = "interactive"
				if *user == "" {
					*user = "validation-only"
				}
			}
		}
		validateDraft(&target.Auth, &target.User)
		validateDraft(&target.Jump.Auth, &target.Jump.User)
		if err := remote.Validate(target); err != nil {
			return err
		}
	}
	return nil
}

// Do not switch the target of a live session or of a previously authorized
// automatic rule. A change to a jump or inherited SSH policy also counts.
func (a *app) importBusy(next profile.Data) bool {
	for _, r := range a.data.Mappings {
		if a.runs[r.ID].running() && !slices.Contains(next.Mappings, r) {
			return true
		}
	}
	for _, p := range a.data.Profiles {
		q, _ := next.Find(p.ID)
		if destination(a.data, p) == destination(next, q) {
			continue
		}
		if a.pendingTasks(p.ID) != 0 {
			return true
		}
		for _, t := range a.tabs {
			if t.actual.ID == p.ID || t.p.ID == p.ID {
				return true
			}
		}
		for _, run := range a.runs {
			if run.running() && run.rule.ProfileID == p.ID {
				return true
			}
		}
		for _, r := range next.Mappings {
			if r.ProfileID == p.ID && (r.OnLaunch || r.OnConnect) {
				return true
			}
		}
		if a.edits != nil {
			for _, c := range a.edits.copies {
				if c.target.ID == p.ID {
					return true
				}
			}
		}
	}
	return false
}

func (a *app) applyBackup(sel importSelection, mode profile.DuplicatePolicy, paths map[backupPath]string, problem *ui.Signal[message], req importCredentials) {
	if a.writing || a.closing {
		return
	}
	base := a.data
	a.writing = true
	problem.Set(message{text: a.tr("正在校验…", "Validating…")})
	a.jobs.Go(func() {
		b, err := sel.selection()
		if err == nil {
			b, err = replacePaths(b, paths)
		}
		var plan profile.ImportPlan
		var next profile.Data
		if err == nil {
			plan, err = req.plan(b, base, mode)
			next = plan.Data
		}
		if err == nil {
			err = validateImport(next)
		}
		changedKey := err == nil && !req.localKeysUnchanged(b, plan)
		secrets, keys := req.resolve(plan, base)
		required := approvals(plan, base, keys)
		guard := guardRestore(next, secrets, keys)
		a.post(func() {
			if err == nil && !req.confirmed.covers(required) {
				a.writing = false
				a.save()
				problem.Set(failure(a.tr("请在预览中确认私钥保护或对外监听地址", "Confirm key protection or public listeners in the preview")))
				return
			}
			if err != nil || changedKey || !sameImportBase(base, a.data) || a.importBusy(guard) {
				a.writing = false
				a.save() // Flush any recent connections queued during validation.
				text := a.tr("请检查路径、设置和引用，或选择重命名副本。", "Check paths, preferences and references, or rename copies.")
				if req.xshell || req.tabby != nil {
					text = a.tr("请检查分组和重复项，或选择重命名副本。", "Check the group and duplicates, or choose Rename copies.")
				}
				if changedKey {
					text = a.tr("所选私钥已变化或不可用。请重新选择或清除关联。", "A selected key changed or is unavailable. Reselect or clear the keys.")
				} else if err == nil {
					text = a.tr("请先停止受影响的会话、任务和自动映射。", "Stop affected sessions, tasks and automatic mappings first.")
				}
				problem.Set(failure(text))
				return
			}
			// Use the same serialized atomic writer as profile edits. Publish
			// to the UI only after the replacement has actually succeeded.
			select {
			case <-a.saves:
			default:
			}
			a.saves <- writeRequest{previous: base, data: next, secrets: secrets, keys: keys, complete: func(saved profile.Data, err error) {
				a.writing = false
				if err != nil {
					a.data.Retired = saved.Retired
					problem.Set(failure(a.tr("导入失败，原配置未变。检查凭据库和目录后重试，或仅恢复配置。", "Import failed. Original configuration retained. Check vault and folders, retry or choose configuration only.")))
					a.save()
					return
				}
				saved.Recent, saved.Layout = a.data.Recent, a.data.Layout
				a.finish()
				if saved.Settings.Points != a.data.Settings.Points {
					for _, t := range a.tabs {
						if t.p.Terminal.Points == 0 {
							t.points = saved.Settings.Points
						}
					}
				}
				a.data = saved
				if b.Preferences != nil {
					a.preferences()
				}
				bump(a.mappingRev)
				bump(a.revision)
				a.save()
				a.importResult(plan, req, len(secrets), len(keys))
			}}
		})
	})
}
