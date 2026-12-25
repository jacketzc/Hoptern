package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/egoist/mygo/ui"
)

type quitCounts struct {
	terminals, transfers, mappings, edits int
	updateDownload                        bool
}

func (a *app) quitSummary(fresh map[string]string) quitCounts {
	q := quitCounts{transfers: a.pendingTasks(""), edits: a.countPendingEdits(fresh)}
	q.updateDownload = a.updates.cancelDownload != nil
	for _, t := range a.tabs {
		if t.mappingFilter == nil && t.queueView == nil && t.files == nil && !t.failed.Peek() {
			q.terminals++
		}
	}
	for _, r := range a.runs {
		if r.running() {
			q.mappings++
		}
	}
	return q
}

func (a *app) closeWindow() {
	if a.closing || a.writing {
		return
	}
	if a.modal.Peek() {
		// Match Escape: dismiss a nested confirmation before its parent form.
		if len(a.dialogs) > 0 {
			if dismiss := a.dialogs[0].dismissChild; dismiss != nil && dismiss() {
				return
			}
		}
		a.modal.Set(false)
		return
	}
	if !a.hideToTray() {
		a.requestQuit()
	}
}

// Menus always request a full exit. Inspect the actual files off the UI
// thread, even for stopped copies. A stale watcher sample, an unreadable
// file or a save by atomic replacement must not bypass confirmation.
func (a *app) requestQuit() {
	if a.closing || a.writing || a.modal.Peek() || len(a.dialogs) > 0 {
		return
	}
	var names []string
	if a.edits != nil {
		for _, c := range a.edits.copies {
			if c.record.Uploaded != "" {
				names = append(names, c.record.filename(c.dir))
			}
		}
	}
	if len(names) == 0 && a.quitSummary(nil) == (quitCounts{}) {
		a.quit()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	summary := ui.NewSignal("")
	d := &dialog{cancel: cancel}
	d.build = func() {
		ui.Text(func() string {
			if v := summary.Get(); v != "" {
				return v
			}
			return a.tr("正在检查编辑副本…", "Checking edit copies…")
		})
		a.actions(func() {
			ui.PrimaryButton(a.tr("退出", "Quit")).Disabled(func() bool { return summary.Get() == "" }).OnClick(func() { cancel(); a.finish(); a.quit() })
		})
	}
	a.show(d)
	finish := func(fresh map[string]string) {
		if ctx.Err() != nil || len(a.dialogs) == 0 || a.dialogs[0] != d || !a.modal.Peek() {
			return
		}
		q := a.quitSummary(fresh)
		if q == (quitCounts{}) {
			cancel()
			a.finish()
			a.quit()
			return
		}
		summary.Set(fmt.Sprintf(a.tr("退出 Hoptern？\n活动终端 %d · 未完成传输 %d · 运行映射 %d · 未上传副本 %d\n传输断点和编辑副本将保留，重启后需手动恢复。", "Quit Hoptern?\nActive terminals %d · Unfinished transfers %d\nRunning mappings %d · Pending edit copies %d\nCheckpoints and copies stay on disk for manual recovery."), q.terminals, q.transfers, q.mappings, q.edits))
		if q.updateDownload {
			summary.Set(summary.Peek() + a.tr("\n退出将取消更新下载并清理未完成的文件。", "\nQuitting cancels the update download and removes the partial file."))
		}
	}
	if len(names) == 0 {
		finish(nil)
		return
	}
	a.jobs.Go(func() {
		scan, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		fresh := make(map[string]string, len(names))
		for _, name := range names {
			if scan.Err() != nil {
				break
			}
			fresh[name], _ = readEdit(scan, nil, name, io.Discard)
		}
		a.post(func() { finish(fresh) })
	})
}
