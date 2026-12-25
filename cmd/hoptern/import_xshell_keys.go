package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/xshell"
)

// All paths here come from a local multi-select dialog, never from a session.
// Only paths and content IDs survive validation. Hoptern does not copy keys.
type xshellKeys struct {
	paths   []string
	digests map[string]string
	display map[string]string
	byID    map[string]*ui.Signal[string]
	shared  map[*ui.Signal[string]]int
}

func readXshellKeys(paths []string) (*xshellKeys, int) {
	if len(paths) > exportKeyCountLimit {
		return nil, len(paths)
	}
	k := &xshellKeys{digests: make(map[string]string), display: make(map[string]string)}
	names := map[string]int{}
	failed, total := 0, 0
	for _, path := range paths {
		if _, seen := k.digests[path]; seen {
			continue
		}
		raw, err := archive.ReadKey(path)
		if err != nil {
			failed++
			continue
		}
		total += len(raw)
		if total > exportKeysLimit {
			clear(raw)
			return nil, len(paths)
		}
		k.digests[path] = archive.KeyID(raw)
		clear(raw)
		k.paths = append(k.paths, path)
		names[strings.ToLower(filepath.Base(path))]++
	}
	if len(k.paths) == 0 {
		return nil, failed
	}
	for _, path := range k.paths {
		base := filepath.Base(path)
		k.display[path] = base
		if names[strings.ToLower(base)] > 1 {
			k.display[path] += "  ·  " + filepath.Dir(path)
		}
	}
	return k, failed
}

// A name is only a suggestion. Never guess between two files or two
// independent archives. A renamed file can be assigned using the drop-down.
func (k *xshellKeys) match(src importSource) {
	type group struct {
		label   xshell.KeyLabel
		archive int
		single  string
	}
	groups := make(map[group]*ui.Signal[string])
	uses := make(map[xshell.KeyLabel]int)
	k.byID = make(map[string]*ui.Signal[string])
	k.shared = make(map[*ui.Signal[string]]int)
	if src.tabby != nil {
		// Never match an untrusted Tabby path to a local key, even by name.
		for id := range src.tabby.keyCounts {
			k.byID[id] = ui.NewSignal("")
		}
		return
	}
	for _, p := range src.Backup.Profiles {
		if p.Auth != "pending" || p.AuthHint != "key" {
			continue
		}
		row := src.xshellRows[p.ID]
		g := group{label: row.keyLabel, archive: row.archive}
		if g.label == (xshell.KeyLabel{}) {
			g.single = p.ID
		}
		if groups[g] == nil {
			groups[g] = ui.NewSignal("")
			uses[g.label]++
		}
		k.byID[p.ID] = groups[g]
		k.shared[groups[g]]++
	}
	candidates := make(map[xshell.KeyLabel][]string)
	targets := make(map[string]int)
	for _, path := range k.paths {
		base := filepath.Base(path)
		add := func(name string) {
			label := xshell.Label(name)
			candidates[label] = append(candidates[label], path)
			targets[path] += uses[label]
		}
		add(base)
		ext := filepath.Ext(base)
		switch strings.ToLower(ext) {
		case ".pem", ".key", ".openssh":
			add(strings.TrimSuffix(base, ext))
		}
	}
	for g, choice := range groups {
		if paths := candidates[g.label]; len(paths) == 1 && targets[paths[0]] == 1 {
			choice.Set(paths[0])
		}
	}
}

// Recheck only files selected for sessions that will actually be written.
func (r importCredentials) localKeysUnchanged(b profile.Backup, plan profile.ImportPlan) bool {
	if !r.xshell && r.tabby == nil {
		return true
	}
	checked := map[string]bool{}
	for _, p := range b.Profiles {
		path := p.KeyPath
		if path == "" || plan.Skipped[p.ID] || checked[path] {
			continue
		}
		id, picked := r.localKeyIDs[path]
		if !picked {
			return false
		}
		raw, err := archive.ReadKey(path)
		ok := err == nil && archive.KeyID(raw) == id
		clear(raw)
		if !ok {
			return false
		}
		checked[path] = true
	}
	return true
}

func (a *app) xshellKeyPicker(v *importView, open func(mygo.OpenDialogOptions) ([]string, error)) {
	for _, p := range v.src.Backup.Profiles {
		if p.AuthHint == "key" {
			a.renderLocalKeyPicker(v, open)
			return
		}
	}
}

func (a *app) renderLocalKeyPicker(v *importView, open func(mygo.OpenDialogOptions) ([]string, error)) {
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
		formButton(a.tr("选择 OpenSSH 私钥…", "Choose OpenSSH keys…"), func() {
			if v.pickingKeys.Peek() || a.writing {
				return
			}
			owner := a.dialogs[0]
			opts := mygo.OpenDialogOptions{Parent: a.w, Multiple: true, ShowHiddenFiles: true,
				Title: a.tr("选择从 Xshell 导出的 OpenSSH 私钥（可多选）", "Choose OpenSSH private keys exported from Xshell")}
			if v.src.tabby != nil {
				opts.Title = a.tr("选择本机 OpenSSH 私钥（可多选）", "Choose local OpenSSH private keys")
			}
			v.pickingKeys.Set(true)
			a.jobs.Go(func() {
				paths, err := open(opts)
				var keys *xshellKeys
				var failed int
				if err == nil && len(paths) > 0 {
					keys, failed = readXshellKeys(paths)
				}
				a.post(func() {
					if a.closing || !a.modal.Peek() || len(a.dialogs) == 0 || a.dialogs[0] != owner {
						return
					}
					v.pickingKeys.Set(false)
					if err != nil {
						v.keyWarning.Set(a.tr("无法打开文件选择器", "Cannot open the file picker"))
						return
					}
					if len(paths) == 0 {
						return
					}
					if keys != nil {
						keys.match(v.src)
					}
					v.localKeys.Set(keys)
					v.keyWarning.Set("")
					if failed > 0 {
						v.keyWarning.Set(fmt.Sprintf(a.tr("跳过 %d 个文件。请选择有效的本机 OpenSSH 私钥，最多 256 个、合计 8 MiB。", "Files skipped: %d. Choose valid local OpenSSH keys (up to 256 files, 8 MiB total)."), failed))
					}
				})
			})
		}).Disabled(v.pickingKeys.Get)
		ui.Show(func() bool { return v.localKeys.Get() != nil }, func() {
			formButton(a.tr("清除关联", "Clear key links"), func() {
				v.localKeys.Set(nil)
				v.keyWarning.Set("")
			}).Disabled(v.pickingKeys.Get)
		})
	})
	ui.Text(func() string {
		if v.pickingKeys.Get() {
			return a.tr("正在检查所选私钥…", "Checking selected keys…")
		}
		if keys := v.localKeys.Get(); keys != nil {
			linked, total := 0, 0
			for id, choice := range keys.byID {
				if v.checked[id].Get() {
					total++
					if choice.Get() != "" {
						linked++
					}
				}
			}
			if v.src.tabby != nil {
				return fmt.Sprintf(a.tr("已关联 %d / %d 个私钥会话。每个会话请选择一个文件。仅保存路径。", "Keys linked for %d of %d key sessions. Select one per session. Only paths are saved."), linked, total)
			}
			return fmt.Sprintf(a.tr("已关联 %d / %d 个私钥会话。请核对文件名，共享引用会同步更改。仅保存路径，请保留原文件。", "Keys linked for %d of %d key sessions. Check the filenames. Shared selections change together. Keep the original files."), linked, total)
		}
		if v.src.tabby != nil {
			return a.tr("不会读取 Tabby 中的私钥路径。请重新选择本机文件，再为每个会话指定一个，也可首次打开时补充。", "Tabby key paths are ignored. Reselect local files and assign one per session, or choose on first open.")
		}
		return a.tr("可多选，也可稍后补充。在 Xshell 的「工具 → 用户密钥管理器」中导出为 OpenSSH 格式。", "Optional. In Xshell, use Tools → User Key Manager to export OpenSSH keys. You can select several at once.")
	}).Style(s.Width(s.Fill), s.TextColor(formHint))
	ui.Show(func() bool { return v.keyWarning.Get() != "" }, func() {
		ui.Text(v.keyWarning.Get).Style(s.Width(s.Fill), s.TextColor(danger))
	})
}

func (a *app) xshellKeyChoice(keys *xshellKeys, id string) {
	choice := keys.byID[id]
	if choice == nil {
		return
	}
	label := a.tr("本机私钥", "Local key")
	if n := keys.shared[choice]; n > 1 {
		label = fmt.Sprintf(a.tr("共享私钥 × %d", "Shared key × %d"), n)
	}
	formRow(label, func() {
		ui.SelectNamed(choice, append([]string{""}, keys.paths...), func(path string) string {
			if path == "" {
				return a.tr("首次打开时选择", "Choose on first open")
			}
			return keys.display[path]
		}).Tooltip(choice.Get).Style(formControl(), s.Width(s.Fill))
	})
}
