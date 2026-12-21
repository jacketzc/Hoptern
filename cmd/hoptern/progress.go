package main

import (
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"path"
)

type queueView struct{}

func (a *app) queuePanel(t *tab) {
	a.transfersView(t).Style(s.Height(155), s.Grow(0), s.MaxHeight(s.Percent(45)))
}
func (a *app) transfersView(t *tab) ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1), s.Background(side), s.Padding(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Text(a.tr("传输", "Transfers")).Style(s.Grow(1))
			if t.files != nil {
				tool("arrow-up-down", a.tr("所有传输", "All transfers"), 16, a.openTransfers)
			}
		})
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Overflow(s.Scroll)).Children(func() {
			ui.Dynamic(func() {
				a.fileRev.Get()
				for _, job := range a.queue.Snapshot() {
					if t.files != nil && job.Target != t.actual {
						continue
					}
					ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Gap(6), s.Align(s.Center)).Children(func() {
						direction := "download"
						if job.Upload {
							direction = "upload"
						}
						icon(direction, 16)
						ui.Text(job.Target.Host+" · "+path.Base(job.Source)).Tooltip(job.Source+" → "+job.Destination).Style(s.Grow(1), s.SingleLine(true))
						ui.Text(fmt.Sprintf("%d / %d B", job.Offset, job.Size))
						ui.Text(job.State+" "+job.Reason).Tooltip(job.Reason).Style(s.MaxWidth(s.Percent(45)), s.SingleLine(true))
					})
				}
			})
		})
	})
}
