package main

import (
	"context"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
)

type filePage struct {
	lease         transfer.Lease
	online        bool
	ctx           context.Context
	cancel        context.CancelFunc
	local, remote *filePane
	split         *ui.Signal[float32]
}

type filePane struct {
	remote   bool
	dir      string
	address  *ui.Signal[string]
	rows     *ui.Signal[[]fileEntry]
	selected *ui.Set[string]
	table    ui.Element
	cancel   context.CancelFunc
	rev      int
	loading  bool
	status   *ui.Signal[string]
}

type fileEntry struct {
	os.FileInfo
	path string
}

func (a *app) newFilePage(t *tab) *filePage {
	pane := func(remote bool) *filePane {
		return &filePane{remote: remote, address: ui.NewSignal(""), rows: ui.NewSignalFunc[[]fileEntry](nil, func(a, b []fileEntry) bool { return false }), selected: ui.NewSet[string](), status: ui.NewSignal("")}
	}
	return &filePage{local: pane(false), remote: pane(true), split: ui.NewSignal(float32(50))}
}

func (a *app) stopBrowser(t *tab) {
	f := t.files
	if f == nil {
		return
	}
	if f.cancel != nil {
		f.cancel()
	}
	f.online = false
	f.lease = transfer.Lease{}
	for _, p := range []*filePane{f.local, f.remote} {
		p.rev++
		p.loading = false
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
	a.readFiles(t, f.local, f.local.dir)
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
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			f.lease, f.online = lease, true
			t.state.Set(a.tr("已连接", "Connected"))
			a.readFiles(t, f.remote, f.remote.dir)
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

func fileNameOK(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

func listFiles(ctx context.Context, client *sftp.Client, dir string) (string, []fileEntry, error) {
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
	if !path.IsAbs(dir) {
		return "", nil, os.ErrInvalid
	}
	dir = path.Clean(dir)
	var infos []os.FileInfo
	if client != nil {
		infos, err = client.ReadDirContext(ctx, dir)
	} else {
		var d *os.File
		d, err = os.Open(dir)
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
		name := info.Name()
		if !fileNameOK(name) || seen[name] {
			return "", nil, os.ErrInvalid
		}
		seen[name] = true
		entries = append(entries, fileEntry{info, path.Join(dir, name)})
	}
	slices.SortFunc(entries, func(a, b fileEntry) int {
		if a.IsDir() != b.IsDir() {
			if a.IsDir() {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name(), b.Name())
	})
	return dir, entries, ctx.Err()
}

func (a *app) readFiles(t *tab, p *filePane, dir string) {
	f := t.files
	if f.ctx == nil || f.ctx.Err() != nil || p.remote && !f.online {
		return
	}
	if p.cancel != nil {
		p.cancel()
	}
	ctx, cancel := context.WithCancel(f.ctx)
	p.cancel = cancel
	p.rev++
	p.loading = true
	p.status.Set(a.tr("正在读取…", "Loading…"))
	var client *sftp.Client
	if p.remote {
		client = f.lease.Client
	}
	if dir != "" && !path.IsAbs(dir) {
		dir = path.Join(p.dir, dir)
	}
	a.jobs.Go(func() {
		resolved, entries, err := listFiles(ctx, client, dir)
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			p.loading = false
			if err != nil {
				p.status.Set(err.Error())
				p.address.Set(p.dir)
				return
			}
			p.dir = resolved
			p.address.Set(resolved)
			p.selected.Clear()
			p.rows.Set(entries)
			p.status.Set(fmt.Sprint(len(entries)) + a.tr(" 项", " items"))
		})
	})
}

func (f *filePage) other(p *filePane) *filePane {
	if p.remote {
		return f.local
	}
	return f.remote
}

func (a *app) sendFiles(t *tab, p *filePane, sources []string, dest string) {
	f := t.files
	if !f.online || p.loading || f.other(p).loading || dest == "" || len(sources) == 0 {
		a.notice.Set(failure(a.tr("请连接后选择文件及目标目录", "Connect and select files and a destination")))
		return
	}
	a.enqueueFiles(t, !p.remote, sources, dest)
}

func (a *app) activateFile(t *tab, p *filePane, e fileEntry) {
	if e.IsDir() {
		a.readFiles(t, p, e.path)
		return
	}
	a.sendFiles(t, p, []string{e.path}, t.files.other(p).dir)
}
