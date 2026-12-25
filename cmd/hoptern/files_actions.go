package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
)

func (a *app) fileMenu(m *ui.Menu, t *tab, p *filePane, width int) {
	entries := p.selectedEntries()
	one := len(entries) == 1
	none := len(entries) == 0
	rev := p.rev
	active := func() bool { return a.current.Peek() == t && p.rev == rev && p.ready() }
	item := func(label, op string, disabled bool) {
		m.Item(label).Disabled(disabled || !p.ready()).OnClick(func() {
			if active() {
				a.actOnFiles(t, p, entries, op)
			}
		})
	}
	if !p.remote || one && !entries[0].Mode().IsRegular() {
		m.Item(a.tr("打开", "Open")).Disabled(!one || !p.ready()).OnClick(func() {
			if active() {
				a.activateFile(t, p, entries[0])
			}
		})
	}
	other := t.files.other(p)
	otherRev := other.rev
	m.Item(a.transferVerb(p) + "    " + a.keyText("transfer")).Disabled(none || !t.files.online || !p.ready() || !other.ready()).OnClick(func() {
		if active() && other.rev == otherRev {
			a.transferEntries(t, p, entries)
		}
	})
	if one && p.remote && entries[0].Mode().IsRegular() {
		e := entries[0]
		m.Item(a.tr("下载到…", "Download to…")).Disabled(!p.ready()).OnClick(func() {
			if active() {
				a.downloadTo(t, e)
			}
		})
		for _, otherApp := range []bool{false, true} {
			label := a.tr("编辑", "Edit")
			if otherApp {
				label = a.tr("使用其他程序编辑…", "Edit with…")
			}
			m.Item(label).Disabled(!p.ready()).OnClick(func() {
				if active() {
					a.startEdit(t, e, otherApp)
				}
			})
		}
	}
	if one && !p.remote {
		m.Item(a.tr("在文件管理器中定位", "Show in file manager")).OnClick(func() {
			if active() {
				a.revealLocal(entries[0].path)
			}
		})
	}
	if p.remote && one && entries[0].IsDir() {
		m.Item(a.tr("打开新终端（登录目录）", "Open new terminal (login folder)")).OnClick(func() {
			if active() {
				a.fileTerminal(t, entries[0].path)
			}
		})
	}
	m.Separator()
	item(a.tr("新建文件", "New file"), "touch", false)
	item(a.tr("新建文件夹", "New folder")+"    "+a.keyText("mkdir"), "mkdir", false)
	item(a.tr("重命名", "Rename")+"    "+a.keyText("rename"), "rename", !one)
	item(a.tr("移动到…", "Move to…")+"    "+a.keyText("move"), "move", none)
	if p.remote {
		if t.files.lease.CopyData == nil {
			m.Item(a.tr("服务器不支持安全复制", "Safe server-side copy unavailable")).Disabled(true)
		} else {
			regular := true
			for _, e := range entries {
				regular = regular && e.Mode().IsRegular()
			}
			item(a.tr("在服务器复制文件到…", "Copy files on server to…"), "copy", none || !regular)
		}
	} else {
		item(a.tr("复制到…", "Copy to…"), "copy", none)
	}
	item(a.tr("删除…", "Delete…")+"    "+a.keyText("delete"), "delete", none)
	item(a.tr("属性", "Properties")+"    "+a.keyText("properties"), "properties", !one)
	item(a.tr("修改权限…", "Permissions…"), "chmod", none)
	m.Separator()
	m.Submenu(a.tr("位置", "Go"), func(m *ui.Menu) {
		m.Item(a.tr("后退", "Back") + "    " + a.keyText("back")).Disabled(p.index < 1).OnClick(func() { a.fileHistory(t, p, -1) })
		m.Item(a.tr("前进", "Forward") + "    " + a.keyText("forward")).Disabled(p.index+1 >= len(p.history)).OnClick(func() { a.fileHistory(t, p, 1) })
		m.Item(a.parentLabel() + "    " + a.keyText("parent")).Disabled(p.parentDir() == "").OnClick(func() {
			if p.rev == rev {
				a.fileParent(t, p)
			}
		})
		m.Separator()
		a.filePlacesMenu(m, t, p)
	})
	m.Item(a.tr("刷新", "Refresh") + "    " + a.keyText("refresh")).OnClick(func() { a.readFiles(t, p, p.dir) })
	m.Item(a.tr("名称筛选", "Filter by name") + "    " + a.keyText("filter")).OnClick(func() { a.fileFilter(t, p) })
	m.Item(a.tr("显示隐藏项", "Show hidden") + "    " + a.keyText("hidden")).Checked(p.hidden).OnClick(func() { a.toggleHidden(t, p) })
	m.Submenu(a.tr("列", "Columns"), func(m *ui.Menu) { a.columnMenu(m, p, width) })
	m.Item(a.tr("最大化或还原", "Maximize or restore")).OnClick(func() { t.files.togglePane(p) })
}

func (a *app) fileInput(title, value string, submit func(string)) {
	v := ui.NewSignal(value)
	a.show(&dialog{build: func() {
		ui.Text(title).Style(s.Shrink(1), s.Overflow(s.Scroll))
		done := func() { a.finish(); submit(v.Peek()) }
		input := ui.TextInput(v).OnSubmit(done)
		input.Style(s.Width(s.Fill)).Focus()
		input.SetTextSelection(0, utf8.RuneCountInString(value))
		a.actions(func() { ui.PrimaryButton(a.tr("确定", "OK")).OnClick(done) })
	}})
}

func (a *app) fileFilter(t *tab, p *filePane) {
	if p.filterBox.Valid() {
		p.filterBox.Focus()
		return
	}
	a.fileInput(a.tr("名称筛选", "Filter by name"), p.filter.Peek(), func(v string) {
		p.filter.Set(v)
		a.projectFiles(t, p)
	})
}

func (a *app) fileAction(t *tab, p *filePane, op string) {
	if p.ready() {
		a.actOnFiles(t, p, p.selectedEntries(), op)
	}
}

func (a *app) actOnFiles(t *tab, p *filePane, entries []fileEntry, op string) {
	if len(entries) == 0 && op != "touch" && op != "mkdir" {
		return
	}
	ctx, dir, rev := t.files.ctx, p.dir, p.rev
	lease := t.files.lease
	var c *sftp.Client
	if p.remote {
		c = t.files.lease.Client
	}
	run := func(value string) {
		if !p.ready() || p.rev != rev || ctx.Err() != nil || a.current.Peek() != t {
			return
		}
		if (op == "touch" || op == "mkdir" || op == "rename") && !filePaths(p.remote).ValidName(value) {
			a.notice.Set(failure(a.tr("名称无效，请改名或跳过", "Invalid name. Rename or skip this item.")))
			return
		}
		p.busy = true
		p.status.Set(a.tr("正在处理…", "Working…"))
		a.jobs.Go(func() {
			var err error
			if op == "copy" && c != nil {
				err = copyRemoteFiles(ctx, lease, dir, value, entries)
			} else {
				err = runFileOp(ctx, c, op, dir, value, entries)
			}
			a.post(func() {
				if ctx.Err() != nil {
					return
				}
				p.busy = false
				if err != nil && a.current.Peek() == t {
					message := fileText(err.Error())
					if errors.Is(err, os.ErrExist) {
						message = a.tr("目标重名，请改名或跳过", "Destination exists. Rename or skip this item.") + " · " + message
					}
					a.notice.Set(failure(message))
				}
				a.readFiles(t, p, dir)
			})
		})
	}
	switch op {
	case "touch":
		a.fileInput(a.tr("新建文件", "New file")+" · "+fileText(dir), "", run)
	case "mkdir":
		a.fileInput(a.tr("新建文件夹", "New folder")+" · "+fileText(dir), "", run)
	case "rename":
		if len(entries) == 1 {
			a.fileInput(a.tr("重命名", "Rename"), entries[0].Name(), run)
		}
	case "move":
		a.fileInput(a.tr("移动到目录", "Move to directory"), dir, run)
	case "copy":
		a.fileInput(a.tr("复制到目录", "Copy to directory"), dir, run)
	case "chmod":
		a.fileInput(a.tr("Unix 权限（八进制）", "Unix permissions (octal)"), fmt.Sprintf("%03o", entries[0].Mode().Perm()), run)
	case "delete":
		var text strings.Builder
		fmt.Fprintf(&text, a.tr("永久删除 %d 项及其内容？符号链接只删除链接本身。", "Permanently delete %d items and their contents? Links will be removed without following them."), len(entries))
		for _, e := range entries {
			fmt.Fprintf(&text, "\n%q", e.path)
		}
		a.ask(text.String(), a.tr("删除", "Delete"), func() { run("") }, nil)
	case "properties":
		if len(entries) == 1 {
			a.fileProperties(t, p, entries[0])
		}
	}
}

func (a *app) fileProperties(t *tab, p *filePane, e fileEntry) {
	text := fileText(e.path) + "\n" + a.fileKind(e) + " · " + e.Mode().String() + fmt.Sprintf(" (%03o)", e.Mode().Perm()) + "\n" + e.ModTime().Local().Format("2006-01-02 15:04:05 MST")
	if e.Mode().IsRegular() {
		text += fmt.Sprintf("\n%d B", e.Size())
	}
	if p.remote {
		uid, gid := e.ids()
		text += fmt.Sprintf("\nUID %d · GID %d", uid, gid)
	}
	ctx, rev := t.files.ctx, p.rev
	var c *sftp.Client
	if p.remote {
		c = t.files.lease.Client
	}
	show := func(target string) {
		if ctx.Err() != nil || rev != p.rev || a.current.Peek() != t {
			return
		}
		a.show(&dialog{buttonsOnly: true, build: func() {
			ui.Text(text).Style(s.Shrink(1), s.Overflow(s.Scroll))
			if target != "" {
				ui.Text("→ "+fileText(target)).Style(s.Shrink(1), s.Overflow(s.Scroll))
				ui.Button(a.tr("进入链接目录", "Follow directory link")).OnClick(func() {
					a.finish()
					if p.rev == rev && ctx.Err() == nil {
						a.readFiles(t, p, target)
					}
				})
			}
			ui.Button(a.tr("关闭", "Close")).OnClick(a.finish).Focus()
		}})
	}
	if !e.link() {
		show("")
		return
	}
	a.jobs.Go(func() {
		target, err := fileLink(c, e.path)
		a.post(func() {
			if err != nil {
				if ctx.Err() == nil && a.current.Peek() == t && rev == p.rev {
					a.notice.Set(failure(fileText(err.Error())))
				}
				return
			}
			show(target)
		})
	})
}

// Enter and explicit Open do not inherit either double-click preference.
// Remote regular files have separate Download and Edit menu items.
func (a *app) activateFile(t *tab, p *filePane, e fileEntry) {
	if !a.currentEntry(t, p, e) {
		return
	}
	switch {
	case e.link():
		a.fileProperties(t, p, e)
	case e.IsDir():
		a.readFiles(t, p, e.path)
	case !e.Mode().IsRegular():
		a.fileProperties(t, p, e)
	case p.remote:
		a.transferEntries(t, p, []fileEntry{e})
	default:
		a.openLocalText(t, e)
	}
}

func (a *app) currentEntry(t *tab, p *filePane, e fileEntry) bool {
	if !p.ready() || a.current.Peek() != t || t.files.ctx == nil || t.files.ctx.Err() != nil || filePaths(p.remote).Dir(e.path) != p.dir {
		return false
	}
	current, ok := p.visible[e.path]
	return ok && sameFileEntry(e, current.FileInfo, p.remote)
}

func (a *app) doubleClickFile(t *tab, p *filePane, e fileEntry, click fileClick) {
	if !e.Mode().IsRegular() {
		a.activateFile(t, p, e)
		return
	}
	if !a.currentEntry(t, p, e) {
		return
	}
	switch {
	case p.remote && a.data.Settings.DoubleClickEdit:
		a.startEdit(t, e, false)
	case !p.remote && !a.data.Settings.DoubleClickUpload:
		a.openLocalText(t, e)
	case !click.foldersReady:
		a.notice.Set(failure(a.tr("请先确认两侧目录", "Confirm both folders first")))
	case !a.clickLeaseOpen(click):
		return
	case p.remote || click.pending != nil:
		// transferEntries also owns the pending-upload rejection and prompt.
		a.transferEntries(t, p, []fileEntry{e})
	default:
		a.checkClickedUpload(t, p, e, click)
	}
}

// A closed lease can precede the UI's stopBrowser callback. The queue can
// acquire a separate connection, so check the browser lease at admission.
func (a *app) clickLeaseOpen(click fileClick) bool {
	select {
	case <-click.done:
		a.notice.Set(failure(a.tr("连接已断开，请重新连接", "Disconnected. Reconnect before transferring.")))
		return false
	default:
		return true
	}
}

func (a *app) checkClickedUpload(t *tab, p *filePane, e fileEntry, click fileClick) {
	// Local mounts can block. Compare the actual source with the listing,
	// then revalidate both panes and the original connection on the UI thread.
	f, ctx, route := t.files, t.files.ctx, t.actual
	a.jobs.Go(func() {
		err := checkFileDir(nil, filepath.Dir(e.path))
		if err == nil {
			err = checkFileEntry(nil, e)
		}
		a.post(func() {
			if ctx.Err() != nil || t.files != f || t.actual != route || !a.data.Settings.DoubleClickUpload ||
				!a.currentEntry(t, p, e) || p.clickTarget(f, e) != click {
				return
			}
			if err != nil {
				a.notice.Set(failure(a.tr("来源文件已更改或不可用，请刷新后重新选择", "Source changed or unavailable. Refresh and select again.")))
				return
			}
			if a.clickLeaseOpen(click) {
				a.transferEntries(t, p, []fileEntry{e})
			}
		})
	})
}

// A server-side operation has no local payload. Publish only after copy-data closes both handles and the size agrees.
func copyRemoteFiles(ctx context.Context, l transfer.Lease, dir, dest string, entries []fileEntry) error {
	c := l.Client
	if c == nil || l.CopyData == nil {
		return errors.ErrUnsupported
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !e.Mode().IsRegular() || !filePaths(true).ValidName(e.Name()) || e.path != path.Join(dir, e.Name()) {
			return os.ErrInvalid
		}
		if err := checkFileDir(c, dir); err != nil {
			return err
		}
		if err := checkFileDir(c, dest); err != nil {
			return err
		}
		if err := checkFileEntry(c, e); err != nil {
			return err
		}
		final := path.Join(dest, e.Name())
		if _, err := c.Lstat(final); err == nil {
			return os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		private := path.Join(dest, ".hoptern-copy-"+rand.Text())
		if err := c.Mkdir(private); err != nil {
			return err
		}
		if err := c.Chmod(private, 0700); err != nil {
			return err
		}
		info, err := c.Lstat(private)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode().Perm() != 0700 {
			return errors.New("server copy staging is not private")
		}
		stage := path.Join(private, rand.Text())
		if err := l.CopyData(e.path, stage, e.Size()); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := checkFileEntry(c, e); err != nil {
			return err
		}
		if err := checkFileDir(c, private); err != nil {
			return err
		}
		st, err := c.Lstat(stage)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() != e.Size() {
			return errors.New("server copy verification failed")
		}
		if remote.SupportsHardlink(c) {
			if err = c.Link(stage, final); err != nil {
				return err
			}
			if err = checkFileEntry(c, fileEntry{st, stage}); err != nil {
				return err
			}
			if err = c.Remove(stage); err != nil {
				return err
			}
		} else if err = renameRemoteNew(ctx, c, fileEntry{st, stage}, final); err != nil {
			return err
		}
		if err = c.RemoveDirectory(private); err != nil {
			return err
		}
	}
	return nil
}

// Keep the native save dialog separate from the transfer's own conflict
// decision. Selecting an existing path grants no overwrite permission.
func (a *app) downloadTo(t *tab, e fileEntry) {
	f, p := t.files, t.files.remote
	ctx, rev := f.ctx, p.rev
	name := e.Name()
	if !filePaths(false).ValidName(name) {
		name = ""
	}
	opts := mygo.SaveDialogOptions{Parent: a.w, Title: a.tr("下载到", "Download to"), DefaultPath: filepath.Join(f.local.dir, name)}
	a.jobs.Go(func() {
		dest, err := mygo.Dialog.Save(opts)
		a.post(func() {
			if ctx.Err() != nil || a.current.Peek() != t || !a.currentRoute(t.actual) || !f.online {
				return
			}
			if err != nil {
				a.notice.Set(failure(fileText(err.Error())))
				return
			}
			if dest == "" {
				return
			}
			if p.rev != rev || !p.ready() {
				a.notice.Set(failure(a.tr("请重新选择源文件", "Select the source file again")))
				return
			}
			a.enqueueDownloadTo(t, e.path, dest)
		})
	})
}

func (a *app) enqueueDownloadTo(t *tab, source, dest string) {
	lease := t.files.lease
	a.enqueueBatch(t, []transfer.Request{{
		Target: a.liveRoute(t.actual), Source: source, Destination: dest,
		HostKey: lease.HostKey, JumpKey: lease.JumpKey,
	}})
}
