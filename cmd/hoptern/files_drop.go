package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type fileDrag struct {
	source                 *filePane
	sourceRev, targetRev   int
	sourceView, targetView int
	paths                  []string
}

func fileDragStart(t *tab, p *filePane, indices []int) any {
	f := t.files
	if !f.online || !p.ready() || !f.other(p).ready() || len(indices) == 0 {
		return nil
	}
	d := fileDrag{source: p, sourceRev: p.rev, targetRev: f.other(p).rev, sourceView: p.viewRev, targetView: f.other(p).viewRev}
	rows := p.rows.Peek()
	for _, i := range indices {
		if i < 0 || i >= len(rows) || rows[i].link() {
			return nil
		}
		d.paths = append(d.paths, rows[i].path)
	}
	return d
}

func (d fileDrag) valid(f *filePage, target *filePane) bool {
	return f.online && d.source == f.other(target) && d.source.ready() && target.ready() && d.source.rev == d.sourceRev && target.rev == d.targetRev &&
		d.source.viewRev == d.sourceView && target.viewRev == d.targetView
}

func (p *filePane) dropDir(folder string) string {
	if folder == "" {
		return p.dir
	}
	if e, ok := p.visible[folder]; ok && e.IsDir() && filePaths(p.remote).Dir(folder) == p.dir {
		return folder
	}
	return ""
}

func (a *app) fileDropTarget(el ui.Element, t *tab, p *filePane, folder string) {
	f := t.files
	over := ui.NewSignal(false)
	el.Style(s.BorderWidth(1), s.BorderColor(func() s.Color {
		if over.Get() {
			return accent
		}
		return s.Transparent
	}))
	el.OnDragOver(func(d fileDrag, on bool) { over.Set(on && d.valid(f, p)) }).OnDrop(func(d fileDrag, _ ui.Point) {
		if d.valid(f, p) {
			a.sendFiles(t, d.source, d.paths, p.dropDir(folder))
		}
	})
	if !p.remote {
		return
	}
	// MyGo sends leave before drop, and when crossing rows. Keep the
	// directory revision through that event, resetting only after a true exit.
	el.OnFileDragOver(func(on bool) {
		p.hoverSeq++
		seq := p.hoverSeq
		if on {
			if !p.hovering {
				p.hoverRev, p.hoverView = p.rev, p.viewRev
				p.hovering = true
			}
		} else {
			a.post(func() {
				if p.hoverSeq == seq {
					p.hovering = false
				}
			})
		}
		over.Set(on && p.ready() && f.online && p.hoverRev == p.rev && p.hoverView == p.viewRev)
	}).OnFileDrop(func(paths []string) {
		stale := p.hovering && (p.hoverRev != p.rev || p.hoverView != p.viewRev)
		p.hovering = false
		if stale || !el.Valid() {
			return
		}
		sources := slices.Clone(paths)
		for i, name := range sources {
			if !filepath.IsAbs(name) || strings.ContainsRune(name, 0) || filepath.Clean(name) == filepath.Dir(name) {
				return
			}
			sources[i] = filepath.Clean(name)
		}
		// Capture the visible object by its full path. A later projection can
		// put a different folder at the same row while Lstat is running.
		dest, rev := p.dropDir(folder), p.rev
		if !p.ready() || !f.online || dest == "" || len(sources) == 0 || !a.directUploadReady(t) {
			return
		}
		ctx, lease := f.ctx, f.lease
		// Native drops only supply paths. Snapshot their types before queue admission.
		a.jobs.Go(func() {
			dirs := make(map[string]bool, len(sources))
			for _, source := range sources {
				info, err := os.Lstat(source)
				if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
					a.post(func() {
						a.notice.Set(failure(a.tr("无法读取拖入的文件或目录", "Cannot read dropped file or directory")))
					})
					return
				}
				dirs[source] = info.IsDir()
			}
			a.post(func() {
				if a.current.Peek() == t && t.files == f && ctx.Err() == nil && f.lease.Client == lease.Client &&
					f.lease.Done == lease.Done && p.rev == rev && p.ready() && f.online && p.dropDir(folder) == dest && a.directUploadReady(t) {
					a.enqueueTyped(t, true, sources, dest, dirs)
				}
			})
		})
	})
}
