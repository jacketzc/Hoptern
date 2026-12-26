package main

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	native "github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

// queueView owns presentation state for one tab. Tasks belong to the manager.
type queueView struct {
	collapsed *ui.Signal[bool]
	percent   *ui.Signal[float32]
	host      *ui.Signal[string]
	selected  *ui.Set[string]
	expanded  *ui.Set[string]
}

func (v *queueView) init() {
	if v.selected != nil {
		return
	}
	v.collapsed = ui.NewSignal(false)
	v.percent = ui.NewSignal(float32(30))
	v.host = ui.NewSignal("")
	v.selected = ui.NewSet[string]()
	v.expanded = ui.NewSet[string]()
}

func (a *app) transfersView(t *tab) ui.Element {
	return a.transferQueue(t, true)
}

func (a *app) transferQueue(t *tab, global bool) ui.Element {
	v := t.queueView
	v.init()
	scope := &t.actual
	if global {
		scope = nil
	}
	snapshot := ui.NewMemoFunc(func() []transfer.Task {
		a.fileRev.Get()
		return a.queue.Snapshot()
	}, slices.Equal)
	scoped := ui.NewMemoFunc(func() []transfer.Task {
		tasks := snapshot.Get()
		if scope == nil {
			return tasks
		}
		var filtered []transfer.Task
		for _, task := range tasks {
			if a.sameLiveRoute(task.Target, *scope) {
				filtered = append(filtered, task)
			}
		}
		return filtered
	}, slices.Equal)
	header := func(expanded bool, toggle func()) {
		ui.Row().Style(s.Width(s.Fill), s.Height(34), s.NoShrink(true), s.PaddingX(6), s.Gap(4), s.Align(s.Center),
			s.When(!expanded, s.Height(28))).Children(func() {
			if !global {
				label := a.tr("收起或展开传输队列", "Collapse or expand transfer queue")
				a.queueDisclosure(label, func() bool { return expanded }, toggle)
			}
			ui.Text(a.tr("传输", "Transfers")).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontWeight(s.Bold))
			if !global {
				a.queueIcon("arrow-right", a.tr("打开全局传输", "Open global transfers"), a.openTransfers)
			}
			issues := ui.NewMemoFunc(func() []string { return queueIssues(scoped.Get(), v.host.Get()) }, slices.Equal)
			ui.Show(func() bool { return len(issues.Get()) > 0 }, func() {
				ui.Button(func() string { return fmt.Sprintf(a.tr("需要处理 · %d", "Review · %d"), len(issues.Get())) }).PopoverMenuButton(func(m *ui.Menu) {
					for _, task := range scoped.Peek() {
						if needsReview(task, v.host.Peek()) {
							m.Item(a.queueStatus(task) + " · " + fileText(task.Destination)).OnClick(func() { a.queueDetails(task.ID) })
						}
					}
				}, a.menuOptions())
			})
			a.queueToolbar(v, scoped.Peek, scope)
		})
	}
	panel := func(expanded bool, toggle func()) ui.Element {
		box := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Background(side), s.Overflow(s.Clip))
		if global {
			box.Style(s.Grow(1))
		} else {
			box.Style(s.When(a.islands.Get, s.Radius(islandRadius)))
			if expanded {
				box.Style(s.Height(s.Fill))
			} else {
				box.Style(s.NoShrink(true), s.MarginTop(a.fileGap))
			}
		}
		return box.Children(func() {
			header(expanded, toggle)
			if !expanded {
				return
			}
			if global {
				a.queueHostFilter(v, scoped.Get)
			}
			a.queueList(v, scoped.Get, box.Size(), global)
		})
	}
	if global {
		return panel(true, nil)
	}
	return a.queueResize(t, panel)
}

func (a *app) queueIcon(glyph, label string, click func()) {
	ui.Button("").Style(s.Width(28), s.MinWidth(28), s.Height(27), s.Padding(0), s.NoShrink(true)).
		Label(label).Tooltip(label).OnClick(click).Children(func() { icon(glyph, 15) })
}

func (a *app) queueDisclosure(label string, open func() bool, click func()) {
	ui.Button("").Style(s.Width(28), s.MinWidth(28), s.Height(27), s.Padding(0), s.NoShrink(true)).
		Label(label).Tooltip(label).OnClick(click).Children(func() {
		ui.DynamicOn(open, func(expanded bool) {
			glyph := "chevron-right"
			if expanded {
				glyph = "chevron-down"
			}
			icon(glyph, 15)
		})
	})
}

// Measure only the space below the connection and any upload preview.
// Keep the preferred share and explicit collapse independent of size limits.
func (a *app) queueResize(t *tab, panel func(bool, func()) ui.Element) ui.Element {
	const (
		minFiles = 156 // fixed controls and one complete file row
		minQueue = 76  // queue toolbar and at least one task
	)
	v := t.queueView
	work := ui.Column().Style(s.Width(s.Fill), s.Height(0), s.Grow(1), s.MinHeight(0))
	size := work.Size()
	short := ui.NewMemo(func() bool { return size.Get().Height < minFiles+minQueue+a.fileGap() })
	folded := func() bool { return short.Get() || v.collapsed.Get() }
	toggle := func() {
		if short.Peek() {
			a.openTransfers()
			return
		}
		v.collapsed.Set(!v.collapsed.Peek())
	}
	return work.Children(func() {
		// Give the splitter the displayed share. A key press or drag against
		// a size limit then leaves the preferred share untouched.
		displayed := ui.NewSignal(v.percent.Peek())
		syncShare := func() {
			share := v.percent.Get()
			room := size.Get().Height - a.fileGap()
			if room >= minFiles+minQueue {
				share = max(minQueue*100/room, min(share, (room-minFiles)*100/room))
			}
			displayed.Set(share)
		}
		ui.Effect(syncShare)
		split := ui.SplitVerticalPercent(displayed, func() { a.filePair(t) }, func() {
			panel(true, toggle)
		}).Second().Reset(30).Limits(ui.SplitLimits{FirstMin: minFiles, SecondMin: minQueue}).Collapsed(folded)
		split.OnChange(func() {
			v.percent.Set(displayed.Peek())
			// Reset can write an unclamped 30 even when the preference
			// is already 30, in which case the effect does not run.
			syncShare()
		})
		split.Style(s.Grow(1), s.Height(0), s.MinHeight(0))
		a.styleFileSplit(split)
		// The native divider and list stay mounted while the compact
		// header takes their place, preserving the queue scroll offset.
		ui.Show(folded, func() { panel(false, toggle) })
	})
}

func (a *app) queueHost(t remote.Target) string {
	address := t.User + "@" + net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	a.treeRev.Get()
	if p, ok := a.saved(t.ID); ok && p.Name != "" {
		return p.Name + " · " + address
	}
	return address
}

func (a *app) queueHostFilter(v *queueView, tasks func() []transfer.Task) {
	hosts := ui.NewMemoFunc(func() map[string]string {
		result := make(map[string]string)
		for _, task := range tasks() {
			if _, exists := result[task.Target.ID]; !exists {
				result[task.Target.ID] = a.queueHost(task.Target)
			}
		}
		return result
	}, maps.Equal)
	// A view whose last task disappeared remains navigable after clearing.
	ui.Effect(func() {
		id := v.host.Get()
		if id != "" && hosts.Get()[id] == "" {
			v.host.Set("")
		}
	})
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(3, 6)).Children(func() {
		ui.SelectNamed(v.host, func() []string {
			h := hosts.Get()
			ids := make([]string, 0, len(h))
			for id := range h {
				ids = append(ids, id)
			}
			slices.SortFunc(ids, func(x, y string) int {
				if h[x] == h[y] {
					return strings.Compare(x, y)
				}
				return strings.Compare(h[x], h[y])
			})
			return append([]string{""}, ids...)
		}, func(id string) string {
			if id == "" {
				return a.tr("所有主机", "All hosts")
			}
			return hosts.Get()[id]
		}).Label(a.tr("按主机筛选", "Filter by host")).Style(s.Width(360), s.MaxWidth(s.Percent(100)), s.MinWidth(0))
	})
}

type queueRow struct {
	id          string
	depth       int
	hasChildren bool
}

func queueRows(tasks []transfer.Task, host string, expanded func(string) bool) []queueRow {
	byID := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		if host == "" || task.Target.ID == host {
			byID[task.ID] = true
		}
	}
	children := make(map[string][]string)
	var roots []string
	for _, task := range tasks {
		if !byID[task.ID] {
			continue
		}
		if task.Parent == task.ID || !byID[task.Parent] {
			roots = append(roots, task.ID)
		} else {
			children[task.Parent] = append(children[task.Parent], task.ID)
		}
	}
	var rows []queueRow
	var add func(string, int)
	add = func(id string, depth int) {
		rows = append(rows, queueRow{id, depth, len(children[id]) > 0})
		if len(children[id]) > 0 && expanded(id) {
			for _, child := range children[id] {
				add(child, depth+1)
			}
		}
	}
	for _, id := range roots {
		add(id, 0)
	}
	return rows
}

func (a *app) queueList(v *queueView, tasks func() []transfer.Task, size ui.Reader[ui.Size], global bool) {
	byID := ui.NewMemoFunc(func() map[string]transfer.Task {
		index := make(map[string]transfer.Task)
		for _, task := range tasks() {
			index[task.ID] = task
		}
		return index
	}, nil)
	rows := ui.NewMemoFunc(func() []queueRow {
		return queueRows(tasks(), v.host.Get(), v.expanded.Has)
	}, slices.Equal)
	ui.Effect(func() {
		visible := make(map[string]bool)
		for _, row := range rows.Get() {
			visible[row.id] = true
		}
		for _, id := range v.selected.Keys() {
			if !visible[id] {
				v.selected.Delete(id)
			}
		}
	})
	rowTask := func(id string) transfer.Task { return byID.Get()[id] }
	open := func(r queueRow) {
		task := rowTask(r.id)
		if task.State == transfer.Completed && !task.Upload {
			a.revealLocal(task.Destination)
			return
		}
		a.queueDetails(r.id)
	}
	list := ui.List(rows, func(r queueRow) string { return r.id }, func(r queueRow, row ui.ListRow) {
		task := ui.NewMemo(func() transfer.Task { return rowTask(r.id) })
		a.queueRow(v, r, task.Get, size, global)
		row.Element().ContextMenu(func(m *ui.Menu) { a.queueTaskMenu(m, r.id) })
	}).RowHeight(32).SelectMany(v.selected).OnActivate(open).
		RowLabel(func(r queueRow) string { return queueName(rowTask(r.id)) }).
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.FontSize(12))
	empty := func() bool { return len(rows.Get()) == 0 }
	if !global {
		list.Hidden(empty)
	}
	ui.Show(empty, func() {
		label := a.tr("暂无传输任务", "No transfers")
		if global {
			ui.Text(label).Style(s.Padding(8), s.TextColor(muted), s.NoShrink(true))
			return
		}
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(label).Style(s.TextColor(muted))
		})
	})
}

func downloadDragData(task transfer.Task) (native.Data, bool) {
	name, ok := task.DragDownload()
	if !ok {
		return native.Data{}, false
	}
	data, err := native.FileData(name)
	if err != nil {
		return native.Data{}, false
	}
	paths, err := data.Files()
	if err != nil || len(paths) != 1 || paths[0] != name {
		return native.Data{}, false
	}
	// Native consumers may request the path well after
	// drag start. Recheck before releasing either format.
	offer := func(format native.Format) native.Representation {
		return native.Lazy(format, func() ([]byte, error) {
			if _, valid := task.DragDownload(); !valid {
				return nil, errors.New("下载文件已变化 / Download changed during drag")
			}
			return data.Read(format)
		})
	}
	return native.New(native.NewItem(offer(native.FileList), offer(native.URIList))), true
}

func queueName(task transfer.Task) string { return fileText(filePaths(!task.Upload).Base(task.Source)) }

func (a *app) queueRow(v *queueView, row queueRow, live func() transfer.Task, size ui.Reader[ui.Size], global bool) {
	ui.Row().Style(s.Height(32), s.Width(s.Fill), s.PaddingX(6), s.Gap(6), s.Align(s.Center)).Children(func() {
		if row.depth > 0 {
			ui.Box().Style(s.Width(min(row.depth, 4)*12), s.NoShrink(true))
		}
		if row.hasChildren {
			a.queueDisclosure(a.tr("展开或收起目录任务", "Expand or collapse directory transfers"),
				func() bool { return v.expanded.Has(row.id) }, func() { v.expanded.Toggle(row.id) })
		}
		upload := live().Upload
		glyph, direction := "download", a.tr("下载", "Download")
		if upload {
			glyph, direction = "upload", a.tr("上传", "Upload")
		}
		icon(glyph, 14).Label(direction).Tooltip(direction)
		ui.Show(func() bool { return live().CanDragDownload() }, func() {
			ui.Text(a.tr("拖出", "Drag out")).Style(s.TextColor(accent), s.SingleLine(true), s.NoShrink(true)).
				Tooltip(a.tr("拖动已下载的本地文件到其他应用", "Drag the downloaded file to another application")).
				DragDataFrom(func() native.Data {
					data, ok := downloadDragData(live())
					if !ok {
						a.notice.Set(failure(a.tr("下载文件已变化或无法访问，请重新下载", "Download changed or unavailable. Download again.")))
					}
					return data
				}, native.DragOptions{Operations: native.Copy, Done: func(result native.Result) {
					if result.Err != nil {
						a.notice.Set(failure(fileText(result.Err.Error())))
					}
				}})
		})
		ui.Text(queueName(live())).TooltipTruncated().Style(s.Width(0), s.MinWidth(0), s.Grow(1), s.SingleLine(true))
		if global {
			ui.Show(func() bool { return size.Get().Width >= 645 }, func() {
				ui.Text(a.queueHost(live().Target)).TooltipTruncated().Style(s.Width(132), s.SingleLine(true))
			})
		}
		ui.Text(func() string {
			task := live()
			status := a.queueStatus(task)
			if task.State == transfer.Completed {
				return status + " · 100%"
			}
			if task.Size > 0 {
				return fmt.Sprintf("%s · %.0f%%", status, queueProgress(task)*100)
			}
			return status
		}).Style(s.SingleLine(true), s.NoShrink(true))
		ui.Show(func() bool { return size.Get().Width >= 430 }, func() {
			ui.ProgressBar(func() float64 { return queueProgress(live()) }).Style(s.Width(58), s.Height(5), s.NoShrink(true))
		})
		ui.Show(func() bool { return size.Get().Width >= 520 }, func() {
			ui.Text(func() string { return queueRate(live()) }).Tooltip(a.tr("速率与预计剩余时间", "Speed and estimated time remaining")).
				Style(s.Width(118), s.SingleLine(true), s.NoShrink(true))
		})
		a.menuTool("ellipsis", a.tr("任务操作", "Transfer actions")).Label(a.tr("任务操作", "Transfer actions")).
			PopoverMenuButton(func(m *ui.Menu) { a.queueTaskMenu(m, row.id) }, a.menuOptions())
	})
}

func queueProgress(task transfer.Task) float64 {
	if task.State == transfer.Completed {
		return 1
	}
	if task.Size <= 0 {
		return 0
	}
	return float64(max(0, min(task.Offset, task.Size))) / float64(task.Size)
}

// Include collapsed descendants, preferring the actionable failure over a
// parent that merely reports that one of its children failed.
func queueIssues(tasks []transfer.Task, host string) []string {
	var ids []string
	for _, task := range tasks {
		if needsReview(task, host) {
			ids = append(ids, task.ID)
		}
	}
	return ids
}

func needsReview(task transfer.Task, host string) bool {
	if host != "" && task.Target.ID != host {
		return false
	}
	return task.State == transfer.Conflict || task.State == transfer.Failed && task.Reason != transfer.ChildFailed ||
		task.State == transfer.Paused && task.Reason == transfer.MissingLocal
}
