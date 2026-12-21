package main

import (
	"fmt"
	"os"
	"path"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *app) fileView(t *tab) ui.Element {
	f := t.files
	return ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Height(32), s.NoShrink(true), s.PaddingX(8), s.Align(s.Center), s.Gap(6), s.Background(side)).Children(func() {
			icon("server", 16)
			ui.Text(endpoint(t.p)).Style(s.Grow(1), s.SingleLine(true))
			ui.Text(t.state).Style(s.SingleLine(true))
			ui.Show(t.failed, func() { tool("refresh-cw", a.tr("重连", "Reconnect"), 16, func() { a.reconnectFiles(t) }) })
		})
		ui.SplitPercent(f.split, func() { a.filePaneView(t, f.local) }, func() { a.filePaneView(t, f.remote) }).Reset(50).Limits(ui.SplitLimits{FirstMin: 100, SecondMin: 100}).Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1))
		a.queuePanel(t)
	})
}

func (a *app) filePaneView(t *tab, p *filePane) {
	title, verb, action := a.tr("本地", "Local"), a.tr("上传 →", "Upload →"), "upload"
	if p.remote {
		title, verb, action = a.tr("远程", "Remote"), a.tr("← 下载", "← Download"), "download"
	}
	send := func() { a.sendFiles(t, p, p.selected.PeekKeys(), t.files.other(p).dir) }
	pane := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip))
	size := pane.Size()
	pane.Children(func() {
		ui.Row().Style(s.Height(36), s.NoShrink(true), s.Background(side), s.PaddingX(4), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(s.Grow(1), s.SingleLine(true), s.FontWeight(s.Bold))
			tool("folder-open", a.tr("上级", "Parent"), 16, func() { a.readFiles(t, p, path.Dir(p.dir)) })
			tool("refresh-cw", a.tr("刷新", "Refresh"), 16, func() { a.readFiles(t, p, p.dir) })
			ui.Show(func() bool { return size.Get().Width > 210 }, func() { ui.Button(verb).OnClick(send) }, func() { tool(action, verb, 16, send) })
		})
		ui.TextInput(p.address).OnSubmit(func() { a.readFiles(t, p, p.address.Peek()) }).Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true))
		list := ui.List(p.rows, func(e fileEntry) string { return e.path }, func(e fileEntry, r ui.ListRow) {
			r.Element().ContextMenu(func(m *ui.Menu) { m.Item(verb).OnClick(send) })
			ui.Row().Style(s.Height(s.Fill), s.Align(s.Center), s.Gap(6), s.PaddingX(6)).Children(func() {
				name := "file"
				if e.IsDir() {
					name = "folder"
				} else if e.Mode()&os.ModeSymlink != 0 {
					name = "file-symlink"
				}
				icon(name, 16)
				ui.Text(e.Name()).Style(s.Grow(1), s.SingleLine(true))
				if e.Mode().IsRegular() {
					ui.Text(fmt.Sprint(e.Size())).Style(s.FontSize(12))
				}
			})
		}).SelectMany(p.selected).RowHeight(28).RowLabel(func(e fileEntry) string { return e.Name() }).OnActivate(func(e fileEntry) { a.activateFile(t, p, e) }).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		p.table = list.Element
		p.table.OnKey(func(e ui.KeyEvent) bool { return a.fileKeys(t, &e) })
		ui.Text(p.status).Style(s.Height(20), s.NoShrink(true), s.FontSize(12), s.SingleLine(true), s.PaddingX(6))
	})
}

func (a *app) fileKeys(t *tab, e *ui.KeyEvent) bool {
	if t == nil || t.files == nil || t != a.current.Peek() || a.modal.Peek() || a.openMenus > 0 {
		return false
	}
	f := t.files
	for _, p := range []*filePane{f.local, f.remote} {
		if !p.table.Valid() || !p.table.FocusWithin() {
			continue
		}
		switch {
		case e.Mods == 0 && e.Key == ui.KeyF5:
			a.readFiles(t, p, p.dir)
		case e.Mods == 0 && e.Key == ui.KeyBackspace:
			a.readFiles(t, p, path.Dir(p.dir))
		case e.Mods == ui.Ctrl && e.Key == ui.KeyEnter:
			a.sendFiles(t, p, p.selected.PeekKeys(), f.other(p).dir)
		default:
			return false
		}
		return true
	}
	return false
}
