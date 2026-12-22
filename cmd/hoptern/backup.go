package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/storage"
)

var backupFilter = []mygo.FileFilter{{Name: "Hoptern JSON", Extensions: []string{"json"}}}

const backupLimit = 16 << 20

func (a *app) exportBackup() {
	profiles, favorites, mappings, prefs := ui.NewSignal(true), ui.NewSignal(true), ui.NewSignal(true), ui.NewSignal(true)
	page, problem := ui.NewSignal(0), ui.NewSignal(message{})
	title := a.tr("导出配置", "Export configuration")
	a.show(&dialog{form: true, compact: true, build: func() {
		a.formHeader(title, "upload", page, a.tr("备份内容", "Backup contents"))
		formPages(page, func(int) {
			ui.Checkbox(profiles, a.tr("SSH 档案及分组", "SSH profiles and groups"))
			ui.Checkbox(favorites, a.tr("收藏的连接", "Favorite connections"))
			ui.Checkbox(mappings, a.tr("端口映射", "Port mappings"))
			ui.Checkbox(prefs, a.tr("偏好设置（含本地程序和参数）", "Preferences including programs and arguments"))
			ui.Text(a.tr("JSON 不加密。包含所选项的地址和路径，不含密码、私钥内容或系统凭据。请检查参数是否含有敏感信息。", "JSON is unencrypted. It may include addresses and paths. Passwords, key contents and vault references are excluded. Check arguments for sensitive data.")).Style(s.TextColor(formHint), s.Width(s.Fill))
		})
		formFooter(func() {
			formMessage(problem)
			a.cancelButton()
			primaryAction(a.tr("另存为…", "Save as…")).OnClick(func() {
				b := a.data.Backup(profile.BackupParts{Profiles: profiles.Peek(), Favorites: favorites.Peek(), Mappings: mappings.Peek(), Preferences: prefs.Peek()})
				if len(b.Profiles)+len(b.Groups)+len(b.Favorites)+len(b.Mappings) == 0 && b.Preferences == nil {
					problem.Set(failure(a.tr("请选择非空项目", "Select a non-empty category")))
					return
				}
				a.finish()
				opts := mygo.SaveDialogOptions{Parent: a.w, Title: title, DefaultPath: time.Now().Format("Hoptern-Backup-20060102.json"), Filters: backupFilter, CreateDirectories: true}
				a.jobs.Go(func() {
					name, err := mygo.Dialog.Save(opts)
					if err == nil && name == "" {
						return
					}
					if err == nil {
						err = saveBackup(name, b, a.dir, a.storageDir())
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
	}})
}

func saveBackup(name string, b profile.Backup, roots ...string) error {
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
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > backupLimit {
		return profile.Backup{}, profile.Invalid
	}
	f, err := os.Open(name)
	if err != nil {
		return profile.Backup{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, backupLimit+1))
	if err != nil || len(raw) > backupLimit {
		return profile.Backup{}, profile.Invalid
	}
	return profile.DecodeBackup(raw)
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

func (a *app) importBackup() {
	opts := mygo.OpenDialogOptions{Parent: a.w, Title: a.tr("导入配置", "Import configuration"), Filters: backupFilter}
	base := a.data
	a.jobs.Go(func() {
		names, err := mygo.Dialog.Open(opts)
		if err == nil && len(names) == 0 {
			return
		}
		var b profile.Backup
		var summary profile.BackupSummary
		var missing []backupPath
		if err == nil {
			b, err = readBackup(names[0])
		}
		if err == nil {
			_, summary, err = b.Merge(base, profile.Skip)
			if errors.Is(err, profile.ErrReference) {
				// A colliding name may still be imported as an independent copy.
				_, summary, err = b.Merge(base, profile.Rename)
				summary.New -= summary.Duplicate
			}
		}
		if err == nil {
			missing = missingPaths(b)
		}
		a.post(func() {
			if err != nil {
				a.notice.Set(failure(a.tr("备份无效、档案引用缺失或无法读取", "Invalid or unreadable backup, or missing profile references")))
				return
			}
			a.reviewBackup(b, summary, missing)
		})
	})
}

func (a *app) reviewBackup(b profile.Backup, summary profile.BackupSummary, missing []backupPath) {
	page, problem := ui.NewSignal(0), ui.NewSignal(message{})
	policies := []string{a.tr("跳过", "Skip"), a.tr("重命名副本", "Rename copies"), a.tr("覆盖", "Overwrite")}
	policy := ui.NewSignal(policies[0])
	trust, overwrite, expose := ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false)
	var public []string
	for _, r := range b.Mappings {
		if !net.ParseIP(r.ListenIP).IsLoopback() {
			public = append(public, r.Listen())
		}
	}
	usePrefs := ui.NewSignal(b.Preferences != nil)
	fields := map[backupPath]*ui.Signal[string]{}
	for _, p := range missing {
		fields[p] = ui.NewSignal(p.name)
	}
	labels := []string{a.tr("合并预览", "Merge preview")}
	if len(missing) > 0 {
		labels = append(labels, a.tr("重选路径", "Replace paths"))
	}
	a.show(&dialog{form: true, build: func() {
		a.formHeader(a.tr("导入配置", "Import configuration"), "download", page, labels...)
		formPages(page, func(n int) {
			if n == 1 {
				ui.Text(a.tr("输入本机绝对路径，也可保留原值，稍后在连接或设置中修改。", "Enter a local absolute path or leave unchanged and update later in the editor or preferences.")).Style(s.TextColor(formHint), s.Width(s.Fill))
				for _, p := range missing {
					ui.Text(p.name).Tooltip(p.name).Style(s.Width(s.Fill), s.SingleLine(true))
					label := a.tr("文件", "File")
					if p.directory {
						label = a.tr("目录", "Folder")
					}
					formField(label, fields[p], func() {
						formButton(a.tr("选择…", "Browse…"), func() { a.pickBackupPath(p, fields[p], problem) })
					}).Label(p.name)
				}
				return
			}
			ui.Text(fmt.Sprintf(a.tr("档案新增 %d · 重复 %d · 映射 %d · 收藏 %d · 待重选路径 %d", "New profiles %d · Duplicates %d · Mappings %d · Favorites %d · Paths to review %d"), summary.New, summary.Duplicate, len(b.Mappings), len(b.Favorites), len(missing))).Style(s.Width(s.Fill))
			ui.Text(a.tr("导入后不会连接。导入的映射不自动启动。", "Import opens no connections. Imported mappings have automatic start disabled.")).Style(s.TextColor(formHint), s.Width(s.Fill))
			formRow(a.tr("重复项", "Duplicates"), func() { ui.Select(policy, policies).Style(formControl(), s.Width(s.Fill)) })
			ui.Dynamic(func() {
				if policy.Get() == policies[2] {
					ui.Checkbox(overwrite, a.tr("确认覆盖重复项。身份变更将解除原凭据绑定。", "Overwrite duplicates and retire credentials if identity changes."))
				}
			})
			if len(public) > 0 {
				ui.Text(strings.Join(public, ", ")).Style(s.Width(s.Fill))
				ui.Checkbox(expose, a.tr("允许以上地址启动时对其他设备开放", "Allow these listeners to be reachable by other devices when started"))
			}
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
			primaryAction(a.tr("导入", "Import")).OnClick(func() {
				mode := profile.DuplicatePolicy(slices.Index(policies, policy.Peek()))
				if mode == profile.Overwrite && !overwrite.Peek() || len(public) > 0 && !expose.Peek() || usePrefs.Peek() && !trust.Peek() {
					problem.Set(failure(a.tr("请先确认上方选项", "Confirm the options above first")))
					return
				}
				candidate := b
				if !usePrefs.Peek() {
					candidate.Preferences = nil
				}
				paths := map[backupPath]string{}
				for key, input := range fields {
					paths[key] = input.Peek()
				}
				a.applyBackup(candidate, mode, paths, problem)
			})
		})
	}})
}

func (a *app) pickBackupPath(p backupPath, field *ui.Signal[string], problem *ui.Signal[message]) {
	owner := a.dialogs[0]
	opts := mygo.OpenDialogOptions{Parent: a.w, Title: a.tr("选择本机路径", "Choose a local path"), Directory: p.directory, ShowHiddenFiles: true}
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
	if err := validateKeys(d.Settings.Keys); err != nil {
		return err
	}
	for id, raw := range d.Settings.Keys {
		if !slices.ContainsFunc(allCommands, func(c command) bool { return c.id == id }) {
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

func (a *app) applyBackup(b profile.Backup, mode profile.DuplicatePolicy, paths map[backupPath]string, problem *ui.Signal[message]) {
	if a.writing || a.closing {
		return
	}
	base := a.data
	a.writing = true
	problem.Set(message{text: a.tr("正在校验…", "Validating…")})
	a.jobs.Go(func() {
		b, err := replacePaths(b, paths)
		var next profile.Data
		if err == nil {
			next, _, err = b.Merge(base, mode)
		}
		if err == nil {
			err = validateImport(next)
		}
		a.post(func() {
			if err != nil || a.importBusy(next) {
				a.writing = false
				a.save() // Flush any recent connections queued during validation.
				text := a.tr("请检查路径、设置和引用，或选择重命名副本。", "Check paths, preferences and references, or rename copies.")
				if err == nil {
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
			a.saves <- writeRequest{previous: base, data: next, complete: func(saved profile.Data, err error) {
				a.writing = false
				if err != nil {
					problem.Set(failure(a.tr("导入失败，原配置未变", "Import failed. Original configuration retained.")))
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
				a.notice.Set(message{a.tr("配置已导入", "Configuration imported"), passed})
			}}
		})
	})
}
