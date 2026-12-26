package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
)

// Display server-provided names as text, keeping control characters and
// directional overrides from changing the presentation of adjacent fields.
func fileText(v string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return '�'
		}
		return r
	}, v)
}

func (e fileEntry) link() bool { return e.Mode()&os.ModeSymlink != 0 }
func (e fileEntry) ids() (uint32, uint32) {
	if st, ok := e.Sys().(*sftp.FileStat); ok {
		return st.UID, st.GID
	}
	return 0, 0
}

func compareFiles(a, b fileEntry, order ui.SortOrder) int {
	if a.IsDir() != b.IsDir() {
		if a.IsDir() {
			return -1
		}
		return 1
	}
	var n int
	switch order.Column {
	case "size":
		n = cmp.Compare(a.Size(), b.Size())
	case "modified":
		n = a.ModTime().Compare(b.ModTime())
	case "type":
		n = cmp.Compare(a.Mode().Type(), b.Mode().Type())
	case "mode":
		n = cmp.Compare(a.Mode().Perm(), b.Mode().Perm())
	case "owner", "group":
		au, ag := a.ids()
		bu, bg := b.ids()
		n = cmp.Compare(au, bu)
		if order.Column == "group" {
			n = cmp.Compare(ag, bg)
		}
	}
	if n == 0 {
		n = strings.Compare(a.Name(), b.Name())
	}
	if order.Descending {
		return -n
	}
	return n
}

func fileRows(all []fileEntry, order ui.SortOrder, filter string, hidden bool) ([]fileEntry, map[string]fileEntry) {
	filter = strings.ToLower(filter)
	out := make([]fileEntry, 0, len(all))
	visible := make(map[string]fileEntry, len(all))
	for _, e := range all {
		if !hidden && strings.HasPrefix(e.Name(), ".") || filter != "" && !strings.Contains(strings.ToLower(e.Name()), filter) {
			continue
		}
		out = append(out, e)
		visible[e.path] = e
	}
	slices.SortFunc(out, func(a, b fileEntry) int { return compareFiles(a, b, order) })
	return out, visible
}

// Each result belongs to a single tab, listing, filter and sort order. Keep
// hidden rows out of the selection, even for an action on a maximized pane.
func (a *app) projectFiles(t *tab, p *filePane) {
	ctx := t.files.ctx
	if ctx == nil || ctx.Err() != nil {
		return
	}
	p.viewRev++
	version := p.viewRev
	all, order, filter, hidden := p.all, p.sort.Peek(), p.filter.Peek(), p.hidden
	p.projecting = true
	a.jobs.Go(func() {
		entries, visible := fileRows(all, order, filter, hidden)
		a.post(func() {
			if ctx.Err() != nil || version != p.viewRev {
				return
			}
			p.applyRows(entries, visible)
			p.projecting = false
			if u := t.files.upload.Peek(); u != nil && !p.remote {
				u.selectSources(p)
			}
		})
	})
}

func (p *filePane) applyRows(entries []fileEntry, visible map[string]fileEntry) {
	for _, name := range p.selected.PeekKeys() {
		old, wasVisible := p.visible[name]
		next, stillVisible := visible[name]
		if !wasVisible || !stillVisible || !sameFileEntry(old, next.FileInfo, p.remote) {
			p.selected.Delete(name)
		}
	}
	p.visible = visible
	p.rows.Set(entries)
}

type fileColumn struct {
	id, label        string
	width, threshold int
}
type fileColumns struct {
	widths     [7]int
	show, hide uint8
}

func (a *app) fileColumns(p *filePane) []fileColumn {
	cols := []fileColumn{
		{"name", a.tr("名称", "Name"), 112, 0},
		{"size", a.tr("大小", "Size"), 90, 230},
		{"modified", a.tr("修改时间", "Modified"), 148, 390},
		{"type", a.tr("类型", "Type"), 88, 530},
		{"mode", a.tr("权限", "Mode"), 114, 660},
		{"owner", a.tr("所有者", "Owner"), 80, 750},
		{"group", a.tr("组", "Group"), 80, 840},
	}
	if !p.remote {
		return cols[:5]
	}
	return cols
}

func (c fileColumns) shown(i int, col fileColumn, width int) bool {
	return c.show&(1<<i) != 0 || c.hide&(1<<i) == 0 && width >= col.threshold
}

func (a *app) columnMenu(m *ui.Menu, p *filePane, width int) {
	c := p.columns.Peek()
	for i, col := range a.fileColumns(p) {
		if i == 0 {
			continue
		}
		on := c.shown(i, col, width)
		m.Item(col.label).Checked(on).OnClick(func() {
			if on {
				c.hide |= 1 << i
				c.show &^= 1 << i
			} else {
				c.show |= 1 << i
				c.hide &^= 1 << i
			}
			p.columns.Set(c)
		})
	}
	m.Item(a.tr("自动布局", "Reset layout")).OnClick(func() { p.columns.Set(fileColumns{}) })
}

func (a *app) fileKind(e fileEntry) string {
	switch {
	case e.link():
		return a.tr("链接", "Link")
	case e.IsDir():
		return a.tr("文件夹", "Folder")
	case e.Mode().IsRegular():
		return a.tr("文件", "File")
	default:
		return a.tr("特殊", "Special")
	}
}

func (a *app) fileCell(e fileEntry, id string) string {
	switch id {
	case "name":
		return fileText(e.Name())
	case "size":
		if !e.Mode().IsRegular() {
			return "—"
		}
		n := e.Size()
		if n < 1024 {
			return fmt.Sprintf("%d B", n)
		}
		v := float64(n)
		for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
			v /= 1024
			if v < 1024 {
				return fmt.Sprintf("%.1f %s", v, unit)
			}
		}
	case "modified":
		return e.ModTime().Local().Format("2006-01-02 15:04")
	case "type":
		return a.fileKind(e)
	case "mode":
		return e.Mode().String()
	case "owner":
		u, _ := e.ids()
		return fmt.Sprint(u)
	case "group":
		_, g := e.ids()
		return fmt.Sprint(g)
	}
	return ""
}

func (p *filePane) parentDir() string {
	paths := filePaths(p.remote)
	if !paths.IsAbs(p.dir) || !p.remote && p.dir == filepath.VolumeName(p.dir) {
		return ""
	}
	parent := paths.Dir(p.dir)
	if parent == p.dir {
		return ""
	}
	return parent
}

func (p *filePane) hasParent() bool {
	p.rows.Get() // Each committed listing publishes its directory with the rows.
	return p.parentDir() != ""
}

func (a *app) parentLabel() string { return a.tr("返回上级目录", "Go to parent folder") }

func (a *app) fileParent(t *tab, p *filePane) {
	if dir := p.parentDir(); dir != "" && a.current.Peek() == t && !p.loading && !p.busy {
		a.readFiles(t, p, dir)
	}
}

// Keep navigation outside the selectable rows and their drag indices.
// Consume drops here so the enclosing pane cannot treat ".." as its background.
func (a *app) parentRow(t *tab, p *filePane, pane filePaneSize) {
	ui.Show(p.hasParent, func() {
		label := a.parentLabel()
		row := ui.Row().Style(s.Width(s.Fill), s.Height(28), s.When(pane.compact, s.Height(14), s.FontSize(11)), s.NoShrink(true), s.Align(s.Center), s.PaddingX(6), s.Gap(5), s.Hover(s.Background(selected)), s.Cursor(s.CursorPointer)).Label(label).Tooltip(label)
		row.OnDrop(func(fileDrag, ui.Point) {})
		if p.remote {
			row.OnFileDrop(func([]string) {})
		}
		row.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 1 {
				p.table.Focus()
				a.fileParent(t, p)
			}
		}).Children(func() {
			icon("arrow-up", 16).Style(s.When(pane.compact, s.Height(12), s.Width(12)))
			ui.Text("..")
		})
	})
}

// MyGo calls OnActivate from both Enter and the second pointer press.
// Bind that press to the item and both listings seen on the first press.
// A newly exposed first file after navigating up has no matching press.
type fileClick struct {
	path                    string
	rev, viewRev, targetRev int
	destination             string
	foldersReady            bool
	pending                 *sshUpload
	client                  *sftp.Client
	done                    <-chan struct{}
	hostKey, jumpKey        string
}

func (p *filePane) clickTarget(f *filePage, e fileEntry) fileClick {
	other := f.other(p)
	return fileClick{
		path: e.path, rev: p.rev, viewRev: p.viewRev, targetRev: other.rev, destination: other.dir,
		foldersReady: f.online && f.lease.Client != nil && other.ready() && p.address.Peek() == p.dir && other.address.Peek() == other.dir,
		pending:      f.upload.Peek(), client: f.lease.Client, done: f.lease.Done,
		hostKey: f.lease.HostKey, jumpKey: f.lease.JumpKey,
	}
}

func (a *app) fileTable(t *tab, p *filePane, pane filePaneSize) {
	width := pane.width
	cols := a.fileColumns(p)
	// Row and header widths share one calculation, including at narrow zooms.
	layout := ui.NewMemo(func() [7]int {
		c, available := p.columns.Get(), width()
		w := available
		var sizes [7]int
		for i, col := range cols {
			if c.shown(i, col, available) {
				sizes[i] = c.widths[i]
				if sizes[i] == 0 {
					sizes[i] = col.width
				}
				w -= sizes[i]
			}
		}
		if c.widths[0] == 0 {
			sizes[0] += max(w, 0)
		}
		return sizes
	})
	total := func() float64 {
		w := 0
		for _, size := range layout.Get() {
			w += size
		}
		return float64(w)
	}
	// Reserve the compact parent row before allocating space to headings.
	hideHeadings := func() bool {
		available := pane.Get().Height
		if !pane.hideTools() {
			available -= 28
		}
		if p.hasParent() {
			available -= 14
		}
		return available < 60
	}
	header := ui.Row().Hidden(hideHeadings).Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Background(bar), s.Overflow(s.Clip),
		s.When(pane.compact, s.Height(16), s.FontSize(11))).ContextMenu(func(m *ui.Menu) { a.columnMenu(m, p, width()) })
	header.Children(func() {
		for i, col := range cols {
			ui.Show(func() bool { return layout.Get()[i] > 0 }, func() {
				ui.Row().Style(s.Width(func() s.Length { return s.Px(float32(layout.Get()[i])) }), s.NoShrink(true), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						o := p.sort.Get()
						if o.Column != col.id {
							return col.label
						}
						if o.Descending {
							return col.label + " ↓"
						}
						return col.label + " ↑"
					}).Style(s.Grow(1), s.SingleLine(true), s.Padding(4, 6), s.When(pane.compact, s.PaddingY(0)), s.Hover(s.Background(selected)), s.Cursor(s.CursorPointer)).OnClick(func() {
						o := p.sort.Peek()
						p.sort.Set(ui.SortOrder{Column: col.id, Descending: o.Column == col.id && !o.Descending})
						a.projectFiles(t, p)
					})
					var start, base int
					ui.Box().Style(s.Width(7), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorResizeColumn), s.Hover(s.Background(selected))).OnPointer(func(e ui.PointerEvent) {
						switch e.Kind {
						case ui.PointerPress:
							start, base = int(e.Window.X), layout.Peek()[i]
						case ui.PointerMove:
							if base != 0 {
								c := p.columns.Peek()
								c.widths[i] = max(54, min(1000, base+int(e.Window.X)-start))
								p.columns.Set(c)
							}
						case ui.PointerRelease, ui.PointerCancel:
							base = 0
						}
					}).Children(func() { ui.Box().Style(s.Width(1), s.Height(16), s.Background(border)) })
				})
			})
		}
	})
	a.parentRow(t, p, pane)
	var first fileClick
	// MyGo can still count the next press as a double click after an
	// interruption. Only pair presses made without leaving this list.
	clearPress := func() { first = fileClick{} }
	active := ui.Current().WindowActive()
	ui.Effect(func() {
		if !active.Get() {
			clearPress()
		}
	})
	var keyboard bool
	list := ui.List(p.rows, func(e fileEntry) string { return e.path }, func(e fileEntry, r ui.ListRow) {
		el := r.Element()
		el.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerCancel {
				clearPress()
			}
			if ev.Kind != ui.PointerPress {
				return
			}
			keyboard = false
			if ev.Clicks != 2 {
				clearPress()
				if ev.Button == 0 && ev.Clicks == 1 && p.ready() && a.current.Peek() == t {
					first = p.clickTarget(t.files, e)
				}
			}
		})
		el.ContextMenu(func(m *ui.Menu) { a.fileMenu(m, t, p, width()) })
		if e.IsDir() {
			a.fileDropTarget(el, t, p, e.path)
		}
		ui.Row().Style(s.Height(s.Fill), s.Width(s.Fill), s.Align(s.Center), s.Background(func() s.Color {
			if p.highlights.Has(e.path) && !p.selected.Has(e.path) {
				return selected
			}
			return s.Transparent
		})).Children(func() {
			for i, col := range cols {
				ui.Show(func() bool { return layout.Get()[i] > 0 }, func() {
					ui.Row().Style(s.Width(func() s.Length { return s.Px(float32(layout.Get()[i])) }), s.Align(s.Center), s.NoShrink(true), s.PaddingX(6), s.Gap(5), s.Overflow(s.Clip)).Children(func() {
						if i == 0 {
							name := "file"
							if e.IsDir() {
								name = "folder"
							} else if e.link() {
								name = "file-symlink"
							}
							icon(name, 16)
						}
						ui.Text(a.fileCell(e, col.id)).Style(s.Grow(1), s.SingleLine(true))
					})
				})
			}
		})
	}).SelectMany(p.selected).RowHeight(28).RowWidth(total).ScrollWith(header).RowLabel(func(e fileEntry) string { return fileText(e.Name()) }).OnActivate(func(e fileEntry) {
		if keyboard {
			// MyGo keeps a keyboard cursor even after an orphan press
			// is removed from the selection below.
			if p.selected.PeekHas(e.path) {
				a.activateFile(t, p, e)
			}
		} else if first == p.clickTarget(t.files, e) {
			a.doubleClickFile(t, p, e, first)
		} else if first.rev != p.rev || first.path == "" {
			// MyGo selects before activation. Undo an orphan second press
			// when the parent row has disappeared at the root.
			p.selected.Delete(e.path)
		}
		clearPress()
	}).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	p.table = list.Element.Style(s.Background(bg)).OnFocusLeave(clearPress)
	p.list = list
	scroll := ui.NewScrollState()
	p.table.TrackScroll(scroll)
	// Even selecting and clearing a row while a transfer is in flight
	// means the user has taken control of this view.
	ui.Effect(func() {
		p.selected.Len()
		p.address.Get()
		p.filter.Get()
		p.addressBox.FocusWithin()
		p.filterBox.FocusWithin()
		scroll.Y()
		p.interaction++
	})
	p.table.ContextMenu(func(m *ui.Menu) { a.fileMenu(m, t, p, width()) }).OnKey(func(e ui.KeyEvent) bool {
		keyboard = e.Key == ui.KeyEnter && e.Mods == 0
		clearPress()
		return a.fileKeys(t, &e)
	})
	list.DragRows(func(rows []int) any { return fileDragStart(t, p, rows) })
	list.DragLabel(func(rows []int) string {
		name := fileText(p.rows.Peek()[rows[0]].Name())
		if p.remote {
			return a.tr("仅限双栏，下载后可从队列拖出文件", "Download first, then drag files from Transfers") + " · " + name
		}
		return name
	})
}
