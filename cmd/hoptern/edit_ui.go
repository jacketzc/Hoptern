package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/remote"
)

// An existing copy keeps the route hashed into its record and upload tasks.
// Only a successful Remember can link it to a newer browser in this session.
func (a *app) editForPath(t *tab, name string) (editIdentity, remote.Target) {
	current := a.liveRoute(t.actual)
	key := editKey(current, t.files.lease, name)
	if a.edits.copies[key] != nil {
		return key, current
	}
	for _, old := range a.previousRoutes(current) {
		previous := editKey(old, t.files.lease, name)
		if a.edits.copies[previous] != nil {
			return previous, old
		}
	}
	return key, current
}

func (a *app) startEdit(t *tab, e fileEntry, other bool) {
	if a.edits == nil || !t.files.online || !a.currentRoute(t.actual) || !e.Mode().IsRegular() || !filePaths(true).ValidName(e.Name()) || e.path != path.Join(t.files.remote.dir, e.Name()) {
		return
	}
	key, target := a.editForPath(t, e.path)
	if c := a.edits.copies[key]; c != nil {
		if c.record.Uploaded != "" {
			c.activate(target)
			a.launchEdit(c, other)
		}
		return
	}
	dir := filepath.Join(a.edits.root, editHash(key))
	c := &editCopy{dir: dir, busy: true}
	c.activate(target)
	a.edits.copies[key] = c
	ctx, client := t.files.ctx, t.files.lease.Client
	a.jobs.Go(func() {
		r, err := downloadEdit(ctx, client, dir, key, e)
		a.post(func() {
			if err != nil {
				c.stop()
				delete(a.edits.copies, key)
				if ctx.Err() == nil {
					a.notice.Set(failure(a.tr("无法创建编辑副本", "Cannot create edit copy") + " · " + fileText(err.Error())))
				}
				return
			}
			c.record, c.latest, c.busy = r, r.Original, false
			if ctx.Err() != nil || c.ctx == nil || !a.currentRoute(t.actual) {
				c.stop()
				return
			}
			a.launchEdit(c, other)
		})
	})
}

func validEditor(exe string) bool {
	return filepath.IsAbs(exe) && filepath.Clean(exe) == exe && (filepath.Separator != '\\' || strings.EqualFold(filepath.Ext(exe), ".exe"))
}

func (a *app) launchEdit(c *editCopy, other bool) {
	name, ctx := c.record.filename(c.dir), c.ctx
	exe := a.data.Settings.Editor
	opts := mygo.OpenDialogOptions{Parent: a.w, Title: a.tr("选择可信编辑程序", "Select a trusted editor executable")}
	a.jobs.Go(func() {
		var err error
		if other {
			files, e := mygo.Dialog.Open(opts)
			if e == nil && len(files) == 0 {
				return
			}
			if e != nil {
				err = e
			} else {
				exe = files[0]
			}
		}
		if exe != "" && !validEditor(exe) {
			err = os.ErrInvalid
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			var f *os.File
			f, err = openLocalEntry(name, false)
			if err == nil {
				st, e := f.Stat()
				f.Close()
				if e != nil || !st.Mode().IsRegular() {
					err = errStaleEntry
				}
			}
		}
		if err == nil && exe == "" {
			err = mygo.Shell.OpenPath(name)
		}
		if err == nil && exe != "" {
			// No shell, command line interpolation or remote arguments.
			cmd := exec.Command(exe, name)
			if err = cmd.Start(); err == nil {
				go cmd.Wait()
			}
		}
		if err != nil {
			a.post(func() {
				if ctx.Err() == nil {
					a.editError(c, err)
				}
			})
		}
	})
}

func (a *app) editRoutes(t *tab) map[string]remote.Target {
	current := a.liveRoute(t.actual)
	routes := map[string]remote.Target{editHash(current): current}
	for _, old := range a.previousRoutes(current) {
		routes[editHash(old)] = old
	}
	return routes
}

func (a *app) matchesEdit(t *tab, c *editCopy) bool {
	f := t.files
	target, ok := a.editRoutes(t)[c.record.Route]
	return ok && f.online && f.lease.Client != nil && a.currentRoute(t.actual) &&
		editKey(target, f.lease, c.record.Remote) == c.record.editIdentity
}

func (a *app) editMenu(m *ui.Menu, t *tab) {
	if a.edits == nil {
		return
	}
	m.Item(fmt.Sprintf(a.tr("未上传的编辑副本 · %d", "Pending edit copies · %d"), a.pendingEdits())).Disabled(true)
	var copies []*editCopy
	routes := a.editRoutes(t)
	for key, c := range a.edits.copies {
		if _, ok := routes[key.Route]; ok && c.record.Uploaded != "" {
			copies = append(copies, c)
		}
	}
	slices.SortFunc(copies, func(x, y *editCopy) int { return strings.Compare(x.record.Remote, y.record.Remote) })
	for _, c := range copies {
		target := routes[c.record.Route]
		m.Submenu(fileText(c.record.Remote), func(sub *ui.Menu) {
			matches := a.matchesEdit(t, c)
			sub.Item(a.tr("继续编辑", "Resume editing")).Disabled(!matches).OnClick(func() {
				if a.matchesEdit(t, c) {
					c.activate(target)
					a.launchEdit(c, false)
				}
			})
			sub.Item(a.tr("重新加载远程版本…", "Reload from server…")).Disabled(!matches || c.taskID != "" || c.busy).OnClick(func() {
				a.confirmReloadEdit(t, c)
			})
			sub.Item(a.tr("检查并另存到服务器…", "Review and save as on server…")).Disabled(!matches || c.taskID != "" || c.busy).OnClick(func() {
				if !a.matchesEdit(t, c) || c.taskID != "" || c.busy {
					return
				}
				c.activate(target)
				c.last, c.offered, c.autoName = nil, "", ""
				a.scanEdit(c)
			})
			if c.taskID != "" {
				sub.Item(a.tr("查看传输", "View transfers")).OnClick(a.openTransfers)
			}
			if c.ctx != nil {
				sub.Item(a.tr("停止监测和自动回传", "Stop monitoring and automatic uploads")).OnClick(c.stop)
			}
			sub.Item(a.tr("定位本机副本", "Reveal local copy")).OnClick(func() { mygo.Shell.ShowItemInFolder(c.record.filename(c.dir)) })
		})
	}
	m.Separator()
	m.Item(a.tr("打开全部副本目录", "Open all copies folder")).OnClick(func() {
		root := a.edits.root
		a.jobs.Go(func() {
			if err := mygo.Shell.OpenPath(root); err != nil {
				a.post(func() { a.notice.Set(failure(fileText(err.Error()))) })
			}
		})
	})
}

func (a *app) confirmReloadEdit(t *tab, c *editCopy) {
	ctx, lease := t.files.ctx, t.files.lease
	matches := func() bool {
		return ctx != nil && ctx.Err() == nil && t.files.lease.Client == lease.Client && a.matchesEdit(t, c)
	}
	if c.busy || c.taskID != "" || !matches() {
		return
	}
	c.busy = true
	prompt := a.tr("请先关闭编辑器。有未上传的修改时无法重新加载。远程版本变化后会保留旧文件并停止监测，使用“继续编辑”打开新副本。", "Close your editor first. Pending edits block reload. If the remote version changed, the old file stays on disk and monitoring stops. Use Resume editing to open the new copy.")
	a.ask(fileText(c.record.Remote)+"\n"+prompt, a.tr("重新加载", "Reload"), func() {
		if c.taskID != "" || !matches() {
			c.busy = false
			a.editError(c, errStaleEntry)
			return
		}
		old, dir := c.record, c.dir
		a.jobs.Go(func() {
			r, err := reloadEdit(ctx, lease.Client, dir, old)
			a.post(func() {
				c.busy = false
				if err != nil {
					c.last = nil
					a.editError(c, err)
					a.scanEdit(c)
					return
				}
				if r == old {
					a.notice.Set(message{text: a.tr("远程原件未变化", "Remote original is unchanged")})
					return
				}
				c.stop()
				c.record, c.latest, c.offered, c.last, c.warned = r, r.Uploaded, "", nil, false
				a.notice.Set(message{text: a.tr("已重新加载，请选择“继续编辑”打开新副本", "Reloaded. Select Resume editing to open the new copy.")})
			})
		})
	}, func() { c.busy = false })
}

func (a *app) confirmEdit(c *editCopy, conflict bool) {
	ctx, target := c.ctx, c.target
	c.busy = true
	base := path.Base(c.record.Remote)
	ext := path.Ext(base)
	name := ui.NewSignal(strings.TrimSuffix(base, ext) + "-edited" + ext)
	auto := ui.NewSignal(false)
	problem := ui.NewSignal("")
	a.show(&dialog{cancel: func() { c.busy = false }, build: func() {
		ui.Text(a.tr("回传编辑副本", "Upload edited copy")).Style(s.FontWeight(s.Bold))
		ui.Text(fileText(a.queueHost(target))+" · "+fileText(c.record.Remote)).Style(s.Shrink(1), s.Overflow(s.Scroll))
		if conflict {
			ui.Text(a.tr("冲突：远端原件已变更或丢失。已停止自动回传。", "Conflict. The original changed or disappeared. Automatic uploads stopped.")).Style(s.TextColor(danger))
		}
		ui.Text(a.tr("SFTP 无法安全覆盖特定版本，请用新名称另存。原件将保留。", "SFTP cannot safely replace a specific version. Save under a new name to keep the original."))
		field(a.tr("新文件名", "New name"), name).Focus()
		if !conflict {
			ui.Checkbox(auto, a.tr("仅本次编辑自动回传后续保存，每次在扩展名前加随机后缀", "Automatically upload later saves this session, adding a random suffix before the extension each time"))
		}
		ui.Text(problem).Style(s.TextColor(danger))
		a.actions(func() {
			ui.PrimaryButton(a.tr("另存到服务器", "Save as on server")).OnClick(func() {
				v := name.Peek()
				if !filePaths(true).ValidName(v) || v == base {
					problem.Set(a.tr("请输入其他有效文件名", "Enter a different valid filename"))
					return
				}
				a.finish()
				c.busy = false
				if ctx.Err() != nil || !a.currentRoute(target) {
					a.editError(c, context.Canceled)
					return
				}
				if auto.Peek() && !conflict {
					c.autoName = v
				}
				a.sendEdit(c, v, !conflict)
			})
		})
	}})
}
