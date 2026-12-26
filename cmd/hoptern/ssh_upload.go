package main

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
)

// A preview belongs to one browser lifetime. Only the UI mutates it. Workers
// capture immutable paths and return to this exact preview, never the active tab.
type sshUpload struct {
	origin *tab
	route  remote.Target
	retry  *transfer.Task
	paths  []string
	hint   string

	sources                        []fileEntry
	target                         fileEntry
	initial, selectLocal, checking bool
	note, problem                  string
	revision                       *ui.Signal[int]
}

func (a *app) sshDropTarget(el ui.Element, t *tab) {
	if t.local == nil && t.mappingFilter == nil && t.queueView == nil {
		el.OnFileDrop(func(paths []string) { a.dropSSH(t, paths) })
	}
}

// The file page may outlive the shell. Detach only its pending drop, so
// late checks fail their preview identity guard and queued work continues.
func (a *app) clearShellUpload(origin *tab) {
	if origin.term == nil || origin.local != nil {
		return
	}
	for _, page := range a.tabs {
		if page.files != nil {
			if u := page.files.upload.Peek(); u != nil && u.origin == origin {
				page.files.upload.Set(nil)
			}
		}
	}
}

func (a *app) dropSSH(t *tab, paths []string) {
	if a.closing || a.modal.Peek() || !slices.Contains(a.tabs, t) || t.local != nil || t.queueView != nil || t.mappingFilter != nil {
		return
	}
	if t.temporary {
		a.notice.Set(failure(a.tr("请先保存连接再上传", "Save this connection before uploading")))
		return
	}
	if t.failed.Peek() || t.term == nil {
		a.notice.Set(failure(a.tr("请先重新连接 SSH 再上传", "Reconnect SSH before uploading")))
		return
	}
	// Sample only this shell's OSC 7. Never send input to discover a path.
	dir := t.term.Dir()
	if dir != "/" {
		dir = strings.TrimSuffix(dir, "/")
	}
	if !path.IsAbs(dir) || path.Clean(dir) != dir || !utf8.ValidString(dir) || strings.ContainsRune(dir, 0) {
		dir = ""
	}
	a.previewUpload(&sshUpload{origin: t, route: t.actual, paths: slices.Clone(paths), hint: dir})
}

func (a *app) previewUpload(u *sshUpload) {
	if len(u.paths) == 0 || !a.currentRoute(u.route) {
		a.notice.Set(failure(a.tr("请核对连接设置并重新拖入", "Check connection settings and drop again")))
		return
	}
	for i, name := range u.paths {
		if !filepath.IsAbs(name) || !utf8.ValidString(name) || strings.ContainsRune(name, 0) || filepath.Clean(name) == filepath.Dir(name) {
			a.notice.Set(failure(a.tr("无效的上传来源", "Invalid upload source")))
			return
		}
		u.paths[i] = filepath.Clean(name)
	}
	p, _ := a.saved(u.route.ID)
	t := a.openFilesAt(p, "")
	if t == nil || !a.sameLiveRoute(t.actual, u.route) {
		return
	}
	f := t.files
	if f.local.busy || f.remote.busy {
		a.notice.Set(failure(a.tr("文件操作完成后请重新拖入", "Drop again when file operations finish")))
		return
	}
	u.revision = ui.NewSignal(0)
	u.initial, u.selectLocal = true, true
	f.upload.Set(u)
	f.requestedDir = ""
	f.maximized.Set(nil)
	// Pending place reads still supply favorites. Their open callback picks
	// up the newest batch instead of applying the stored working directory.
	if !f.local.loadingPlaces {
		a.openUploadPane(t, f.local, u)
	}
	if f.online && !f.remote.loadingPlaces {
		a.openUploadPane(t, f.remote, u)
	}
	ctx := f.ctx
	a.jobs.Go(func() {
		sources, err := uploadSources(ctx, u.paths)
		a.post(func() {
			if ctx.Err() != nil || f.upload.Peek() != u {
				return
			}
			if err != nil {
				u.problem = a.tr("来源不可用，请重新拖入普通文件或目录", "Source unavailable. Drop regular files or folders again.")
			} else {
				u.sources = sources
				u.selectSources(f.local)
			}
			bump(u.revision)
		})
	})
}

func (a *app) openUploadPane(t *tab, p *filePane, u *sshUpload) {
	if p.remote {
		a.readFiles(t, p, u.hint) // empty means Getwd, even on an existing page
		return
	}
	p.filter.Set("")
	p.selected.Clear()
	for _, name := range u.paths {
		if strings.HasPrefix(filepath.Base(name), ".") {
			p.hidden = true
		}
	}
	a.readFiles(t, p, filepath.Dir(u.paths[0]))
}

func (u *sshUpload) selectSources(p *filePane) {
	if !u.selectLocal || !p.ready() || len(u.sources) == 0 {
		return
	}
	u.selectLocal = false
	var names []string
	for _, src := range u.sources {
		name := filePaths(false).Join(p.dir, filepath.Base(src.path))
		if row, ok := p.visible[name]; ok && sameFileEntry(src, row.FileInfo, false) {
			names = append(names, name)
		}
	}
	p.selected.Replace(names...)
	if p.list != nil && len(names) > 0 {
		for i, row := range p.rows.Peek() {
			if row.path == names[0] {
				p.list.Reveal(i, 0, 28)
				break
			}
		}
	}
}

func uploadSources(ctx context.Context, paths []string) ([]fileEntry, error) {
	sources := make([]fileEntry, len(paths))
	for i, name := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := localEntryInfo(name)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, os.ErrInvalid
		}
		sources[i] = fileEntry{info, name}
	}
	return sources, nil
}

func uploadDirectory(c *sftp.Client, dir string) (fileEntry, error) {
	if err := checkFileDir(c, dir); err != nil {
		return fileEntry{}, err
	}
	info, err := c.Lstat(dir)
	if err != nil {
		return fileEntry{}, err
	}
	if !info.IsDir() {
		return fileEntry{}, errNotDirectory
	}
	return fileEntry{info, dir}, nil
}

type uploadListing struct {
	target    fileEntry
	temporary bool
}

func listUploadDirectory(ctx context.Context, c *sftp.Client, dir string, initial, unix bool) (uploadListing, []fileEntry, error) {
	var result uploadListing
	if c == nil {
		return result, nil, os.ErrClosed
	}
	for {
		resolved, entries, err := listFiles(ctx, c, dir)
		if err == nil {
			result.target, err = uploadDirectory(c, resolved)
		}
		if err == nil || !initial || result.temporary || ctx.Err() != nil || !uploadTempAllowed(c, unix, dir, err) {
			return result, entries, err
		}
		dir, result.temporary = "/tmp", true
	}
}

// SFTP v3 has no portable way to ask for %TEMP%. Do not infer it from
// a local environment or try /tmp on a Windows drive namespace.
func uploadTempAllowed(c *sftp.Client, unix bool, dir string, err error) bool {
	if !unix || dir == "/tmp" || !errors.Is(err, os.ErrPermission) {
		return false
	}
	home, e := c.Getwd()
	drive := func(s string) bool {
		s = strings.TrimPrefix(s, "/")
		return len(s) >= 2 && s[1] == ':'
	}
	return e == nil && path.IsAbs(home) && !drive(home) && !drive(dir)
}

func (u *sshUpload) beginTarget() bool {
	initial := u.initial && u.retry == nil
	u.initial = false
	u.target = fileEntry{}
	u.note = ""
	bump(u.revision)
	return initial
}

func (a *app) uploadTargetLoaded(u *sshUpload, result uploadListing, initial bool, err error) {
	u.target = result.target
	switch {
	case err != nil && errors.Is(err, os.ErrPermission):
		u.note = a.tr("权限不足，请在远程栏选择其他目录", "Permission denied. Select another remote folder.")
	case err != nil:
		u.note = a.tr("无法读取目标，请检查连接或选择目录", "Cannot read destination. Check the connection or select a folder.")
	case result.temporary:
		u.note = a.tr("原目录权限不足，已改为远端临时目录", "Permission denied in original folder. Using the remote temporary folder.")
	case initial && u.hint == "":
		u.note = a.tr("终端未报告可用目录，使用远端主目录", "No usable shell directory. Using remote home.")
	}
	bump(u.revision)
}

func (a *app) validUpload(t *tab, u *sshUpload) bool {
	f := t.files
	if a.closing || a.current.Peek() != t || !slices.Contains(a.tabs, t) || f.upload.Peek() != u || !f.online ||
		!a.sameLiveRoute(t.actual, u.route) || !a.currentRoute(u.route) || f.ctx.Err() != nil || !f.remote.ready() ||
		f.remote.dir != u.target.path || f.remote.address.Peek() != u.target.path || len(u.sources) == 0 {
		return false
	}
	select {
	case <-f.lease.Done:
		return false
	default:
	}
	if old := u.retry; old != nil {
		task, ok := a.queueFind(old.ID)
		return ok && task.State == transfer.Failed && task.Request == old.Request && task.Reason == old.Reason &&
			old.HostKey == f.lease.HostKey && old.JumpKey == f.lease.JumpKey && path.Dir(old.Destination) != u.target.path
	}
	return slices.Contains(a.tabs, u.origin) && !u.origin.failed.Peek() && u.origin.actual == u.route && u.origin.term != nil
}

func (a *app) confirmUploadDrop(t *tab, u *sshUpload, revision int) {
	if u.checking || u.revision.Peek() != revision {
		return
	}
	if !a.validUpload(t, u) {
		a.notice.Set(failure(a.tr("请检查连接并确认远端目录已加载", "Check the connection and load the remote folder first")))
		return
	}
	f := t.files
	ctx, lease, rev := f.ctx, f.lease, f.remote.rev
	destination := u.target
	u.checking = true
	u.problem = ""
	bump(u.revision)
	a.jobs.Go(func() {
		resolved, err := lease.Client.RealPath(destination.path)
		var target fileEntry
		if err == nil && resolved == destination.path {
			target, err = uploadDirectory(lease.Client, resolved)
		}
		sources, sourceErr := uploadSources(ctx, u.paths)
		a.post(func() {
			if ctx.Err() != nil || f.upload.Peek() != u {
				return
			}
			u.checking = false
			bump(u.revision)
			if f.remote.rev != rev || f.lease.Client != lease.Client || f.lease.HostKey != lease.HostKey || f.lease.JumpKey != lease.JumpKey || !a.validUpload(t, u) {
				u.problem = a.tr("连接或目录已变更，请核对后重新确认", "Connection or folder changed. Review and confirm again.")
				return
			}
			if sourceErr != nil {
				u.sources = nil
				u.problem = a.tr("来源不可用，请重新拖入", "Source unavailable. Drop again.")
				return
			}
			if err != nil || resolved != destination.path || !sameFileEntry(destination, target.FileInfo, true) {
				u.problem = a.tr("目标已变更或不可用，请重新选择并确认", "Destination changed or unavailable. Select and confirm again.")
				a.readFiles(t, f.remote, destination.path)
				return
			}
			dirs := make(map[string]bool, len(sources))
			for i, source := range sources {
				if !sameFileEntry(u.sources[i], source.FileInfo, false) {
					u.sources = sources
					u.problem = a.tr("来源已变更，请核对后重新确认", "Sources changed. Review and confirm again.")
					u.selectLocal = true
					a.openUploadPane(t, f.local, u)
					return
				}
				dirs[source.path] = source.IsDir()
			}
			if a.enqueueTyped(t, true, u.paths, destination.path, dirs) {
				f.upload.Set(nil)
			}
		})
	})
}
