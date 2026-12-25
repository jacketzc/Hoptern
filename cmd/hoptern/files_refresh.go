package main

import (
	"time"

	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
)

type fileViewStamp struct {
	rev, viewRev, interaction int
}

func (p *filePane) stamp() fileViewStamp {
	return fileViewStamp{p.rev, p.viewRev, p.interaction}
}

// The queue appends whole batches atomically. Only transfers initiated
// here may scroll a pane. Old completions and reopened tabs just refresh.
func (f *filePage) trackTransfers(tasks []transfer.Task) {
	for i := len(tasks) - 1; i >= 0; i-- {
		task := tasks[i]
		if task.Parent != "" {
			continue
		}
		p := f.local
		if task.Upload {
			p = f.remote
		}
		f.started[task.Batch] = p.stamp()
		return
	}
}

type publishedEntry struct {
	id, batch, name string
}

func (a *app) refreshTaskSnapshot(t *tab, tasks []transfer.Task) {
	f := t.files
	if a.current.Peek() != t || !f.online || a.modal.Peek() || a.openMenus > 0 {
		return
	}
	if len(tasks) == 0 {
		clear(f.completed)
		clear(f.started)
		return
	}
	var local, remote []publishedEntry
	for i := range tasks {
		task := &tasks[i]
		if task.State != transfer.Completed || f.completed[task.ID] == task.Destination || !a.sameLiveRoute(task.Target, t.actual) {
			continue
		}
		p := f.local
		if task.Upload {
			p = f.remote
			if task.HostKey != f.lease.HostKey || task.JumpKey != f.lease.JumpKey {
				continue
			}
		}
		if p.loading || p.refreshing {
			continue
		}
		paths := filePaths(task.Upload)
		if paths.Key(paths.Dir(task.Destination)) != paths.Key(p.dir) {
			f.completed[task.ID] = task.Destination
			continue
		}
		if !f.canRefresh(p) {
			delete(f.started, task.Batch)
			continue
		}
		item := publishedEntry{task.ID, task.Batch, task.Destination}
		if task.Upload {
			remote = append(remote, item)
		} else {
			local = append(local, item)
		}
	}
	if len(local) > 0 {
		a.refreshPane(t, f.local, local)
	}
	if len(remote) > 0 {
		a.refreshPane(t, f.remote, remote)
	}
}

func (f *filePage) canRefresh(p *filePane) bool {
	if only := f.maximized.Peek(); only != nil && only != p {
		return false
	}
	return p.ready() && !p.hovering && !p.addressBox.FocusWithin() && !p.filterBox.FocusWithin() && p.address.Peek() == p.dir
}

// Unlike navigation, background refresh never writes the address,
// changes history, clears a filter or falls back to a different directory.
func (a *app) refreshPane(t *tab, p *filePane, tasks []publishedEntry) {
	f := t.files
	ctx, dir, stamp := f.ctx, p.dir, p.stamp()
	var c *sftp.Client
	if p.remote {
		c = f.lease.Client
	}
	order, filter, hidden := p.sort.Peek(), p.filter.Peek(), p.hidden
	p.refreshing = true
	a.jobs.Go(func() {
		resolved, all, err := listFiles(ctx, c, dir)
		rows, visible := fileRows(all, order, filter, hidden)
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			p.refreshing = false
			if p.dir != dir || p.rev != stamp.rev || p.viewRev != stamp.viewRev || !f.canRefresh(p) ||
				a.current.Peek() != t || a.modal.Peek() || a.openMenus > 0 {
				return
			}
			for _, task := range tasks {
				f.completed[task.id] = task.name
			}
			if err != nil || resolved != dir {
				p.status.Set(a.tr("无法自动更新，请刷新", "Could not update this folder. Refresh to retry."))
				return
			}
			p.rev++
			p.all = all
			p.applyRows(rows, visible)
			var names []string
			locate := ""
			untouched := p.interaction == stamp.interaction && p.selected.PeekLen() == 0
			for _, task := range tasks {
				if _, ok := visible[task.name]; !ok {
					continue
				}
				names = append(names, task.name)
				if initial, ok := f.started[task.batch]; ok && initial == stamp && untouched {
					locate = task.name
				}
			}
			if len(names) == 0 {
				return
			}
			p.highlights.Replace(names...)
			if p.endHighlight != nil {
				p.endHighlight()
			}
			p.endHighlight = a.c.After(1800*time.Millisecond, func() { p.highlights.Clear() })
			if locate != "" && p.list != nil {
				for i, e := range rows {
					if e.path == locate {
						p.list.Reveal(i, 0, 28)
						break
					}
				}
			}
		})
	})
}
