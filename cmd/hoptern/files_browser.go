package main

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
)

type filePage struct {
	upload        *ui.Signal[*sshUpload]
	requestedDir  string
	completed     map[string]string
	started       map[string]fileViewStamp
	lease         transfer.Lease
	online        bool
	ctx           context.Context
	cancel        context.CancelFunc
	local, remote *filePane
	split         *ui.Signal[float32]
	maximized     *ui.Signal[*filePane]
}

type filePane struct {
	remote             bool
	dir                string
	history, favorites []string
	foreignFavorites   []string
	index              int
	storage            string
	loaded             bool
	loadingPlaces      bool

	// rev invalidates navigation, operations and drags. viewRev is also
	// advanced by filter and sort changes within the same directory.
	rev, viewRev                     int
	cancel                           context.CancelFunc
	loading, busy, stale, projecting bool
	hoverSeq, hoverRev, hoverView    int
	hovering                         bool
	refreshing                       bool
	interaction                      int
	highlights                       *ui.Set[string]
	endHighlight                     func()
	list                             *ui.ListElement[fileEntry, string]

	all                          []fileEntry
	visible                      map[string]fileEntry
	rows                         *ui.Signal[[]fileEntry]
	selected                     *ui.Set[string]
	hidden                       bool
	address, filter, status      *ui.Signal[string]
	sort                         *ui.Signal[ui.SortOrder]
	columns                      *ui.Signal[fileColumns]
	table, addressBox, filterBox ui.Element
}

type fileEntry struct {
	os.FileInfo
	path string
}

func (a *app) newFilePage(t *tab) *filePage {
	pane := func(remote bool) *filePane {
		return &filePane{
			remote: remote, hidden: a.data.Settings.ShowHidden,
			address:    ui.NewSignal(""),
			filter:     ui.NewSignal(""),
			status:     ui.NewSignal(""),
			sort:       ui.NewSignal(ui.SortOrder{Column: "name"}),
			columns:    ui.NewSignal(fileColumns{}),
			rows:       ui.NewSignalFunc[[]fileEntry](nil, nil),
			selected:   ui.NewSet[string](),
			highlights: ui.NewSet[string](),
		}
	}
	// A first listing already includes entries published before the tab opened.
	completed := make(map[string]string)
	if a.queue != nil {
		for _, task := range a.queue.Snapshot() {
			if a.sameLiveRoute(task.Target, t.actual) && task.State == transfer.Completed {
				completed[task.ID] = task.Destination
			}
		}
	}
	split := a.fileSplit
	if split == nil {
		split = ui.NewSignal(float32(50))
	}
	return &filePage{
		upload:    ui.NewSignal[*sshUpload](nil),
		completed: completed,
		started:   make(map[string]fileViewStamp),
		maximized: ui.NewSignal[*filePane](nil),
		local:     pane(false), remote: pane(true),
		split: split,
	}
}

func (a *app) stopBrowser(t *tab) {
	f := t.files
	if f == nil {
		return
	}
	if f.cancel != nil {
		f.cancel()
	}
	f.upload.Set(nil)
	f.online = false
	f.lease = transfer.Lease{}
	for _, p := range []*filePane{f.local, f.remote} {
		p.loadingPlaces = false
		p.rev++
		p.refreshing = false
		p.loading, p.busy, p.stale, p.projecting = false, false, true, false
		p.selected.Clear()
		p.status.Set(a.tr("目录已过期", "Stale listing"))
	}
	t.failed.Set(true)
	t.state.Set(a.tr("已断开 · 目录已过期", "Disconnected · stale listing"))
}

func (a *app) startBrowser(t *tab) {
	f := t.files
	if f.cancel != nil {
		a.stopBrowser(t)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.ctx, f.cancel = ctx, cancel
	t.failed.Set(false)
	t.state.Set(a.tr("正在连接…", "Connecting…"))
	a.loadPlaces(t, f.local)
	target := t.actual
	// The worker owns the lease even if the app exits before processing Post.
	a.jobs.Go(func() {
		lease, err := a.acquireFiles(ctx, target)
		if err != nil {
			a.post(func() {
				if ctx.Err() == nil {
					a.stopBrowser(t)
					t.state.Set(a.tr("连接失败 · 目录已过期", "Connection failed · stale listing") + " · " + err.Error())
				}
			})
			return
		}
		defer lease.Release()
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			f.lease, f.online = lease, true
			t.state.Set(a.tr("已连接", "Connected"))
			a.loadPlaces(t, f.remote)
		})
		select {
		case <-ctx.Done():
		case <-lease.Done:
			a.post(func() {
				if ctx.Err() == nil {
					a.stopBrowser(t)
				}
			})
		}
	})
}

// Some servers implement REALPATH as lexical cleanup. Resolve links before
// processing ".." on those paths, retaining one round trip for normal paths.
func remoteDirectory(ctx context.Context, c *sftp.Client, dir string) (string, error) {
	if !strings.Contains(dir+"/", "/../") {
		return c.RealPath(dir)
	}
	current := "/"
	links := 0
	for dir != "" {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var part string
		part, dir, _ = strings.Cut(dir, "/")
		switch part {
		case "", ".":
			continue
		case "..":
			current = path.Dir(current)
			continue
		}
		next := path.Join(current, part)
		info, err := c.Lstat(next)
		if err != nil {
			return "", err
		}
		if info.IsDir() {
			current = next
			continue
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return "", errNotDirectory
		}
		links++
		if links > 40 {
			return "", errLink
		}
		target, err := c.ReadLink(next)
		if err != nil {
			return "", err
		}
		if path.IsAbs(target) {
			current = "/"
		}
		dir = target + "/" + dir
	}
	return c.RealPath(current)
}

func listFiles(ctx context.Context, client *sftp.Client, dir string) (string, []fileEntry, error) {
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	var err error
	if dir == "" {
		if client != nil {
			dir, err = client.Getwd()
		} else {
			dir, err = os.UserHomeDir()
		}
		if err != nil {
			return "", nil, err
		}
	}
	paths := filePaths(client != nil)
	if !paths.IsAbs(dir) {
		return "", nil, os.ErrInvalid
	}
	if client != nil {
		dir, err = remoteDirectory(ctx, client, dir)
	} else {
		dir, err = filepath.EvalSymlinks(dir)
		// A bare UNC share and the parent of an entry in that share
		// must use the same root spelling.
		if err == nil && filepath.Separator == '\\' && dir == filepath.VolumeName(dir) {
			dir += string(filepath.Separator)
		}
	}
	if err != nil {
		return "", nil, err
	}
	if !paths.IsAbs(dir) || dir != paths.Clean(dir) {
		return "", nil, os.ErrInvalid
	}
	var infos []os.FileInfo
	if client != nil {
		infos, err = client.ReadDirContext(ctx, dir)
	} else {
		// Check the type at open time. The resolved path may have changed
		// to a FIFO or a symlink since EvalSymlinks returned.
		var d *os.File
		d, err = openLocalEntry(dir, true)
		if err == nil {
			defer d.Close()
			infos, err = d.Readdir(-1)
		}
	}
	if err != nil {
		return "", nil, err
	}
	entries := make([]fileEntry, 0, len(infos))
	seen := map[string]bool{}
	for _, info := range infos {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		name := info.Name()
		if !paths.ValidName(name) || seen[name] {
			return "", nil, os.ErrInvalid
		}
		// NTFS directory enumeration can cache an earlier write time.
		// Use the same handle-based snapshot as the later action check.
		// On volumes with lazy IDs also pin file identity before selection.
		if client == nil && filepath.Separator == '\\' {
			if info.IsDir() {
				if current, err := localEntryInfo(paths.Join(dir, name)); err == nil && os.SameFile(info, current) {
					info = current
				}
			} else {
				os.SameFile(info, info)
			}
		}
		seen[name] = true
		entries = append(entries, fileEntry{info, paths.Join(dir, name)})
	}
	return dir, entries, ctx.Err()
}

func (a *app) readFiles(t *tab, p *filePane, dir string) {
	a.navigateFiles(t, p, dir, 0)
}

func (a *app) navigateFiles(t *tab, p *filePane, dir string, step int) {
	a.loadDirectory(t, p, dir, step, nil)
}

// A terminal's last reported directory might have disappeared. Fall back
// to the browser's last location before trying the server home and root.
func (a *app) readPreferredFiles(t *tab, p *filePane, requested, previous string) {
	if requested == "" || requested == previous {
		a.readFiles(t, p, previous)
		return
	}
	a.loadDirectory(t, p, requested, 0, []string{previous})
}

func (a *app) loadDirectory(t *tab, p *filePane, dir string, step int, alternatives []string) {
	f := t.files
	if p.busy || f.ctx == nil || f.ctx.Err() != nil || p.remote && !f.online {
		return
	}
	if p.cancel != nil {
		p.cancel()
	}
	ctx, cancel := context.WithCancel(f.ctx)
	p.cancel = cancel
	p.loadingPlaces = false
	p.rev++
	p.highlights.Clear()
	p.loading = true
	p.status.Set(a.tr("正在读取…", "Loading…"))
	var client *sftp.Client
	if p.remote {
		client = f.lease.Client
	}
	paths := filePaths(p.remote)
	if dir != "" && !paths.IsAbs(dir) && p.dir != "" {
		// Joining lexically here would collapse "link/.." too early.
		sep := paths.Separator()
		dir = strings.TrimSuffix(p.dir, sep) + sep + dir
	}
	u := f.upload.Peek()
	initial := false
	if u != nil && p.remote {
		initial = u.beginTarget()
	}
	unix := f.lease.Unix
	fallback := u == nil && (p.dir == "" || dir == p.dir || len(alternatives) > 0)
	a.jobs.Go(func() {
		var result uploadListing
		var resolved string
		var entries []fileEntry
		var err error
		if u != nil && p.remote {
			result, entries, err = listUploadDirectory(ctx, client, dir, initial, unix)
			resolved = result.target.path
		} else {
			resolved, entries, err = listFiles(ctx, client, dir)
		}
		var warning string
		if err != nil && fallback && ctx.Err() == nil {
			warning = err.Error()
			root := "/"
			if !p.remote {
				root = filepath.VolumeName(dir) + string(os.PathSeparator)
			}
			for _, next := range append(alternatives, "", root) {
				if next == dir {
					continue
				}
				resolved, entries, err = listFiles(ctx, client, next)
				if err == nil {
					break
				}
			}
		}
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			p.loading = false
			if u != nil && f.upload.Peek() == u && p.remote {
				a.uploadTargetLoaded(u, result, initial, err)
			}
			if err != nil {
				p.stale = p.stale || fallback || u != nil
				p.status.Set(err.Error())
				p.address.Set(p.dir)
				return
			}
			if p.dir != resolved {
				p.selected.Clear()
				p.filter.Set("")
				p.remember(resolved, step)
				a.savePlaces(p)
			}
			p.stale = false
			p.address.Set(resolved)
			p.all = entries
			p.status.Set(warning)
			a.projectFiles(t, p)
		})
	})
}

func (p *filePane) ready() bool {
	return !p.projecting && !p.loading && !p.stale && !p.busy && p.dir != ""
}

func (p *filePane) selectedEntries() []fileEntry {
	var out []fileEntry
	for _, name := range p.selected.PeekKeys() {
		if e, ok := p.visible[name]; ok {
			out = append(out, e)
		}
	}
	return out
}

func (a *app) transferSelection(t *tab, p *filePane) {
	a.transferEntries(t, p, p.selectedEntries())
}

// Direct transfers must not bypass the SSH drop preview, even if the
// preview appeared while the OS drop handler was reading local metadata.
func (a *app) directUploadReady(t *tab) bool {
	if t.files.upload.Peek() != nil {
		a.notice.Set(failure(a.tr("请先确认或取消拖入的上传", "Confirm or cancel the dropped upload first") + " · " + fileText(a.queueHost(t.actual))))
		return false
	}
	return true
}

func (a *app) transferEntries(t *tab, p *filePane, entries []fileEntry) {
	paths := make([]string, len(entries))
	for i, e := range entries {
		if !e.IsDir() && !e.Mode().IsRegular() {
			a.notice.Set(failure(a.tr("请选择普通文件或文件夹，链接需显式打开", "Select regular files or folders. Open links explicitly.")))
			return
		}
		paths[i] = e.path
	}
	if p.ready() {
		a.sendFiles(t, p, paths, t.files.other(p).dir)
	}
}

func (f *filePage) other(p *filePane) *filePane {
	if p.remote {
		return f.local
	}
	return f.remote
}

func (a *app) sendFiles(t *tab, p *filePane, sources []string, dest string) {
	f := t.files
	if a.current.Peek() != t || !f.online || !f.other(p).ready() || dest == "" || len(sources) == 0 {
		a.notice.Set(failure(a.tr("请连接后选择文件及目标目录", "Connect and select files and a destination")))
		return
	}
	if !p.remote && !a.directUploadReady(t) {
		return
	}
	dirs := make(map[string]bool, len(sources))
	for _, source := range sources {
		e, ok := p.visible[source]
		if !ok {
			a.notice.Set(failure(a.tr("请刷新并重新选择", "Refresh and select again")))
			return
		}
		dirs[source] = e.IsDir()
	}
	a.enqueueTyped(t, !p.remote, sources, dest, dirs)
}
