package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/storage"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func (a *app) queueStatus(t transfer.Task) string {
	if writeDenied(t) {
		return a.tr("写入被拒绝 · 请改选目录", "Write denied · choose another folder")
	}
	if t.State == transfer.Verifying {
		switch t.Phase {
		case transfer.Publish:
			return a.tr("正在提交", "Publishing")
		case transfer.CheckSource:
			return a.tr("复核源文件", "Checking source")
		case transfer.CheckStage:
			return a.tr("校验临时文件", "Checking staging")
		case transfer.CheckPublished:
			return a.tr("校验已上传文件", "Checking upload")
		case transfer.CheckCleanup:
			return a.tr("核对并清理", "Verifying cleanup")
		case transfer.CheckRecovery:
			return a.tr("核对上次提交", "Checking publication")
		case transfer.CheckOverwrite:
			return a.tr("核对覆盖依据", "Checking overwrite")
		case transfer.Replacing:
			return a.tr("正在原子替换", "Replacing atomically")
		case transfer.CheckPrefix:
			return a.tr("核对断点", "Checking checkpoint")
		}
	}
	if t.ReplacementPending {
		return a.tr("覆盖结果待确认", "Replacement unconfirmed")
	}
	if t.ReplacementDone && t.State != transfer.Completed {
		return a.tr("已覆盖 · 待清理", "Replaced · cleanup pending")
	}
	if t.State == transfer.Paused && t.Reason == transfer.MissingLocal {
		return a.tr("新位置缺失 · 继续以补传", "Missing · resume to download")
	}
	if t.State == transfer.Canceled {
		switch t.Reason {
		case transfer.CancelChecking:
			return a.tr("取消中 · 核实临时文件", "Canceling · checking files")
		case transfer.CancelRemoved:
			return a.tr("已取消 · 已清理", "Canceled · removed")
		case transfer.CancelIncomplete:
			return a.tr("已取消 · 清理未完成", "Canceled · cleanup incomplete")
		default:
			return a.tr("已取消 · 保留临时文件", "Canceled · files kept")
		}
	}
	return a.queueState(t.State)
}

func (a *app) queueState(state string) string {
	switch state {
	case transfer.Queued:
		return a.tr("排队中", "Queued")
	case transfer.Running:
		return a.tr("传输中", "Transferring")
	case transfer.Verifying:
		return a.tr("校验中", "Verifying")
	case transfer.Waiting:
		return a.tr("等待连接", "Waiting for connection")
	case transfer.Paused:
		return a.tr("已暂停", "Paused")
	case transfer.Disconnected:
		return a.tr("断开后暂停", "Paused after disconnect")
	case transfer.Conflict:
		return a.tr("需要处理", "Needs attention")
	case transfer.Failed:
		return a.tr("失败", "Failed")
	case transfer.Completed:
		return a.tr("完成", "Completed")
	case transfer.Canceled:
		return a.tr("已取消", "Canceled")
	}
	return state
}

func queueBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", max(n, 0))
	}
	value := float64(n) / 1024
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		if value < 1024 || unit == "EiB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
		value /= 1024
	}
	return ""
}

func queueRate(task transfer.Task) string {
	if task.State != transfer.Running || task.Speed <= 0 {
		return ""
	}
	rate := queueBytes(task.Speed) + "/s"
	if task.Size <= task.Offset {
		return rate
	}
	seconds := math.Ceil(float64(task.Size-task.Offset) / float64(task.Speed))
	if seconds < float64(math.MaxInt64/int64(time.Second)) {
		rate += " · " + (time.Duration(seconds) * time.Second).String()
	}
	return rate
}

func (a *app) queueActionLabel(action string) string {
	switch action {
	case "pause":
		return a.tr("暂停", "Pause")
	case "resume":
		return a.tr("继续", "Resume")
	case "retry":
		return a.tr("重试", "Retry")
	default:
		return a.tr("取消传输", "Cancel transfer")
	}
}

var queueActions = [...]string{"pause", "resume", "retry", "cancel"}

func queueCan(task transfer.Task, action string) bool {
	switch action {
	case "pause":
		return task.State == transfer.Queued || task.State == transfer.Running ||
			task.State == transfer.Verifying || task.State == transfer.Waiting
	case "resume":
		return task.State == transfer.Paused || task.State == transfer.Disconnected
	case "retry":
		return task.State == transfer.Failed
	case "cancel":
		return task.State != transfer.Completed && task.State != transfer.Canceled && !task.ReplacementPending && !task.ReplacementDone
	}
	return false
}

func (a *app) queueFind(id string) (transfer.Task, bool) {
	for _, task := range a.queue.Snapshot() {
		if task.ID == id {
			return task, true
		}
	}
	return transfer.Task{}, false
}

func (a *app) queueTaskMenu(m *ui.Menu, id string) {
	task, ok := a.queueFind(id)
	if !ok {
		return
	}
	label := a.tr("详情", "Details")
	if task.State == transfer.Conflict {
		label = a.tr("处理冲突", "Resolve conflict")
	}
	m.Item(label).OnClick(func() { a.queueDetails(id) })
	if writeDenied(task) {
		m.Item(a.tr("改选上传目录…", "Choose upload folder…")).OnClick(func() { a.chooseUploadFolder(task) })
	}
	m.Item(a.tr("打开所在目录", "Open containing folder")).OnClick(func() {
		if task.Upload {
			if !a.currentRoute(task.Target) {
				a.notice.Set(failure(a.tr("档案已变更，无法定位", "Profile changed. Cannot open folder.")))
				return
			}
			p, _ := a.saved(task.Target.ID)
			a.openFilesAt(p, filePaths(true).Dir(task.Destination))
		} else if task.State == transfer.Completed {
			a.revealLocal(task.Destination)
		} else {
			a.openLocalFolder(task.Destination)
		}
	})
	m.Item(a.tr("复制目标路径", "Copy destination path")).OnClick(func() { a.c.WriteClipboard(task.Destination) })
	m.Item(a.tr("复制源路径", "Copy source path")).OnClick(func() { a.c.WriteClipboard(task.Source) })
	m.Item(a.tr("清除所有已完成记录", "Clear all completed records")).OnClick(a.clearFinished)
	if task.Parent == "" && task.ExpectedDigest == "" && !task.InCommit && (task.State == transfer.Paused || task.State == transfer.Disconnected || task.State == transfer.Failed || task.State == transfer.Conflict) {
		m.Item(a.tr("重新指定本机路径…", "Change local path…")).OnClick(func() {
			a.fileInput(a.tr("本机绝对路径（含名称），保留原临时文件", "Absolute local path including name. Original partials are kept."), task.LocalPath(), func(name string) {
				if err := a.queue.Relocate(id, name); err != nil {
					a.notice.Set(failure(err.Error()))
				}
				bump(a.fileRev)
			})
		})
	}
	if task.State == transfer.Completed && !task.Directory && task.ExpectedDigest == "" {
		m.Item(a.tr("完整比对 SHA-256", "Compare SHA-256")).OnClick(func() { a.compareTask(task) })
	}
	m.Separator()
	for _, action := range queueActions {
		if queueCan(task, action) {
			m.Item(a.queueActionLabel(action)).OnClick(func() {
				a.queuePerform([]string{id}, action, false)
			})
		}
	}
	if task.Batch != "" {
		m.Item(a.tr("取消整批传输…", "Cancel entire batch…")).OnClick(func() {
			a.queuePerform([]string{id}, "cancel", true)
		})
	}
}

func (a *app) queueToolbar(v *queueView, tasks func() []transfer.Task, scope *remote.Target) {
	a.menuTool("ellipsis", a.tr("队列操作", "Queue actions")).Label(a.tr("队列操作", "Queue actions")).
		PopoverMenuButton(func(m *ui.Menu) {
			var chosen []transfer.Task
			host := v.host.Peek()
			for _, task := range tasks() {
				if v.selected.PeekHas(task.ID) && (host == "" || task.Target.ID == host) {
					chosen = append(chosen, task)
				}
			}
			for _, action := range queueActions {
				var ids []string
				for _, task := range chosen {
					if queueCan(task, action) {
						ids = append(ids, task.ID)
					}
				}
				if len(ids) > 0 {
					label := a.queueActionLabel(action) + fmt.Sprintf(" (%d)", len(ids))
					m.Item(label).OnClick(func() { a.queuePerform(ids, action, false) })
				}
			}
			if len(chosen) > 0 {
				m.Separator()
			}
			m.Item(a.tr("速率限制…", "Speed limit…")).OnClick(a.queueLimit)
			m.Item(a.tr("清除所有已完成记录", "Clear all completed records")).OnClick(a.clearFinished)
			switch {
			case scope != nil:
				host = scope.ID
			case host == "" && len(chosen) > 0:
				host = chosen[0].Target.ID
				for _, task := range chosen[1:] {
					if task.Target.ID != host {
						host = ""
						break
					}
				}
			}
			if host != "" {
				m.Separator()
				m.Item(a.tr("断开主机…", "Disconnect host…")).OnClick(func() {
					a.disconnect(host)
				})
			}
		}, a.menuOptions())
}

func (a *app) queuePerform(ids []string, action string, batch bool) {
	apply := func() {
		var errs []error
		for _, id := range ids {
			var err error
			if action == "resume" || action == "retry" {
				err = a.resumeTask(id, action, batch)
			} else {
				err = a.queue.Action(id, action, "", batch)
			}
			if err != nil {
				errs = append(errs, err)
			}
		}
		bump(a.fileRev)
		if err := errors.Join(errs...); err != nil {
			a.notice.Set(failure(err.Error()))
		}
	}
	if action != "cancel" {
		apply()
		return
	}
	message := fmt.Sprintf(a.tr("取消所选的 %d 项传输？", "Cancel %d selected transfers?"), len(ids))
	if batch {
		message = a.tr("取消此批次的所有未完成传输？", "Cancel all unfinished transfers in this batch?")
	}
	canClean := false
	if !batch && len(ids) == 1 {
		task, ok := a.queueFind(ids[0])
		canClean = ok && task.CanClean
	}
	clean := ui.NewSignal(false)
	a.show(&dialog{build: func() {
		ui.Text(message)
		if canClean {
			ui.Checkbox(clean, a.tr("核实归属后删除此任务的临时文件", "Remove this transfer’s temporary files after verification"))
			ui.Text(a.tr("默认保留。断线或无法确认归属时停止清理。", "Kept by default. Cleanup stops on disconnect or uncertain ownership."))
		} else {
			ui.Text(a.tr("保留临时文件。仅单个传输中的文件可清理，续传的上传不清理，提交中的任务不会中止。", "Keep temporary files. Cleanup requires one active file and excludes resumed uploads. Publication cannot be interrupted."))
		}
		a.actions(func() {
			ui.PrimaryButton(a.queueActionLabel(action)).OnClick(func() {
				a.finish()
				if clean.Peek() {
					action = "cancel-clean"
				}
				apply()
			})
		}).Focus()
	}})
}

func (a *app) queueLimit() {
	title := a.tr("全局传输速率限制", "Global transfer speed limit")
	value := ui.NewSignal(strconv.FormatInt(a.queue.Limit(), 10))
	problem := ui.NewSignal("")
	a.show(&dialog{build: func() {
		apply := func() {
			rate, err := strconv.ParseInt(strings.TrimSpace(value.Peek()), 10, 64)
			if err != nil || rate < 0 {
				problem.Set(a.tr("请输入非负整数。", "Enter a non-negative integer."))
				return
			}
			a.data.Settings.RateLimit = rate
			a.queue.SetLimit(rate)
			a.save()
			a.finish()
		}
		ui.Text(title).Style(s.FontWeight(s.Bold))
		field(a.tr("字节/秒", "Bytes/sec"), value).OnSubmit(apply).Focus()
		ui.Text(a.tr("0 表示不限速。", "0 means unlimited.")).Style(s.TextColor(muted))
		ui.Text(problem).Style(s.TextColor(danger))
		a.actions(func() { ui.PrimaryButton(a.tr("应用", "Apply")).OnClick(apply) })
	}})
}

func queueTimestamp(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("2006-01-02 15:04:05 MST")
}

type uploadReview struct {
	task  transfer.Task
	batch bool
}

// Offer one decision at a time. Revisit pending uploads on the next queue
// tick, including when a dialog closed without any transfer state change.
func (a *app) promptUploadConflict(tasks []transfer.Task) {
	if a.closing || a.uploadReviews != 0 || len(a.dialogs) != 0 || a.modal.Peek() || a.openMenus != 0 {
		return
	}
	t := a.current.Peek()
	if t == nil || t.queueView == nil || a.w != nil && (!a.w.IsVisible() || a.w.IsMinimized()) {
		return // Never interrupt terminal input or bring a hidden window forward.
	}
	// Deliver an explicit review before prompting for another file. The user
	// may have changed tabs, canceled the job or disconnected in the meantime.
	for i := 0; i < len(a.readyReviews); {
		r := a.readyReviews[i]
		if !a.queue.UploadReviewCurrent(r.task) {
			a.readyReviews = slices.Delete(a.readyReviews, i, i+1)
			continue
		}
		if t.files != nil && !a.sameLiveRoute(t.actual, r.task.Target) {
			i++
			continue
		}
		a.readyReviews = slices.Delete(a.readyReviews, i, i+1)
		if r.task.ReviewID != "" {
			a.confirmUpload(r.task, r.batch)
		} else {
			a.queueDetails(r.task.ID)
		}
		return
	}
	for _, task := range tasks {
		if task.State != transfer.Conflict || !task.PromptUpload || t.files != nil && !a.sameLiveRoute(t.actual, task.Target) {
			continue
		}
		if a.queue.TakeUploadConflict(task) {
			a.showQueueDetails(task)
			return
		}
	}
}

func (a *app) queueDetails(id string) {
	task, ok := a.queueFind(id)
	if !ok {
		return
	}
	if task.PromptUpload {
		a.queue.TakeUploadConflict(task)
	}
	a.showQueueDetails(task)
}

func (a *app) showQueueDetails(task transfer.Task) {
	id := task.ID
	conflict := task.State == transfer.Conflict
	restart := task.State == transfer.Failed && !task.Directory && !task.InCommit
	title := a.tr("传输详情", "Transfer details")
	if conflict {
		title = a.tr("处理传输冲突", "Resolve transfer conflict")
	}
	name := ui.NewSignal("")
	applyBatch := ui.NewSignal(false)
	problem := ui.NewSignal("")
	a.show(&dialog{build: func() {
		resolve := func(action string) {
			current, ok := a.queueFind(task.ID)
			if !ok || current.State != task.State || current.Request != task.Request ||
				current.Reason != task.Reason || current.ExistingSize != task.ExistingSize ||
				!current.ExistingModified.Equal(task.ExistingModified) {
				problem.Set(a.tr("任务已更新。请关闭后重新打开详情。", "The transfer changed. Close and reopen its details."))
				return
			}
			var value string
			batch := applyBatch.Peek()
			if action == "rename" {
				value = name.Peek()
				if !filePaths(task.Upload).ValidName(value) || value == filePaths(task.Upload).Base(task.Destination) {
					problem.Set(a.tr("请输入不同的有效文件名，不能包含路径。", "Enter a different, valid file name without a path."))
					return
				}
				batch = false
			}
			if action == "overwrite" || action == "rename" {
				if err := a.authorizeTask(task); err != nil {
					problem.Set(err.Error())
					return
				}
			}
			if action == "overwrite" && task.Upload {
				review, err := a.queue.ReviewUpload(task.ID)
				if err != nil {
					problem.Set(err.Error())
					return
				}
				a.uploadReviews++
				a.finish()
				a.jobs.Go(func() {
					checked := <-review
					a.post(func() {
						a.uploadReviews--
						if checked.State == transfer.Conflict || checked.State == transfer.Failed {
							a.readyReviews = append(a.readyReviews, uploadReview{checked, batch})
						}
						a.promptUploadConflict(nil)
					})
				})
				return
			}
			if err := a.queue.Action(task.ID, action, value, batch); err != nil {
				problem.Set(err.Error())
				return
			}
			bump(a.fileRev)
			a.finish()
		}
		ui.Text(title).Style(s.FontWeight(s.Bold), s.FontSize(15))
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Percent(48)), s.Shrink(1), s.Overflow(s.Scroll), s.Gap(6)).Children(func() {
			ui.Text(a.queueHost(task.Target))
			direction := a.tr("下载", "Download")
			if task.Upload {
				direction = a.tr("上传", "Upload")
			}
			ui.Text(direction + " · " + a.queueStatus(task))
			ui.Text(a.tr("来源", "Source") + " · " + fileText(task.Source))
			ui.Text(queueBytes(task.Size) + " · " + queueTimestamp(task.Modified)).Style(s.TextColor(muted))
			dest := task.Destination
			if task.NameConflict {
				dest = filePaths(task.Upload).Dir(dest)
			}
			ui.Text(a.tr("目标", "Destination") + " · " + fileText(dest))
			if conflict {
				destinationInfo := a.tr("目标大小与修改时间不可用", "Destination size and modification time unavailable")
				if !task.ExistingModified.IsZero() || task.ExistingSize > 0 {
					destinationInfo = queueBytes(task.ExistingSize) + " · " + queueTimestamp(task.ExistingModified)
				}
				ui.Text(destinationInfo).Style(s.TextColor(muted))
			}
			if conflict && task.UploadUnavailable {
				ui.Text(a.tr("服务器不支持 posix-rename@openssh.com，请重命名或跳过。", "Server lacks posix-rename@openssh.com. Rename or skip this file.")).Style(s.TextColor(danger))
			} else if task.Reason != "" && !writeDenied(task) {
				ui.Text(fileText(task.Reason)).Style(s.TextColor(danger))
			}
		})
		if restart {
			ui.Text(a.tr("另存将从头传输并保留原临时文件。", "Save as restarts the transfer and keeps the original partial file."))
		}
		if conflict || restart {
			field(a.tr("新文件名", "New file name"), name)
			if conflict && task.Batch != "" {
				ui.Checkbox(applyBatch, a.tr("仅应用于本批次（重命名仅改单项）", "Apply within this batch (rename affects this item)"))
			}
			ui.Text(problem).Style(s.TextColor(danger))
		}
		dialogButtons(ui.Row()).Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true), s.NoShrink(true), s.Justify(s.End)).Children(func() {
			ui.Button(a.tr("关闭", "Close")).OnClick(a.finish).Focus()
			if task.State == transfer.Paused && task.Reason == transfer.MissingLocal {
				ui.Button(a.tr("重新下载", "Download again")).OnClick(func() { a.finish(); a.queuePerform([]string{id}, "resume", false) })
			}
			if task.State == transfer.Failed {
				if writeDenied(task) {
					ui.Button(a.tr("改选上传目录…", "Choose upload folder…")).OnClick(func() { a.finish(); a.chooseUploadFolder(task) })
				}
				ui.Button(a.tr("重试", "Retry")).OnClick(func() { a.finish(); a.queuePerform([]string{id}, "retry", false) })
			}
			if restart {
				ui.Button(a.tr("另存并重新开始", "Restart as")).OnClick(func() { resolve("rename") })
			}
			if conflict {
				ui.Button(a.tr("取消传输", "Cancel transfer")).OnClick(func() { resolve("cancel") })
				ui.Button(a.tr("跳过", "Skip")).OnClick(func() { resolve("skip") })
				ui.Button(a.tr("重命名", "Rename")).OnClick(func() { resolve("rename") })
				if !task.Upload && !task.Directory && !task.NameConflict {
					ui.Button(a.tr("覆盖", "Overwrite")).OnClick(func() { resolve("overwrite") })
				}
				if task.Upload && task.RecheckUpload {
					ui.Button(a.tr("重新检查目标", "Recheck destination")).OnClick(func() { resolve("overwrite") })
				} else if task.Upload && (task.CanOverwrite || task.UploadUnavailable) {
					ui.Button(a.tr("覆盖文件", "Overwrite file")).Disabled(func() bool { return !task.CanOverwrite }).OnClick(func() { resolve("overwrite") })
				}
			}
		})
	}})
}

func (a *app) confirmUpload(t transfer.Task, batch bool) {
	dismiss := func() { a.queue.DismissUploadReview(t.ID, t.ReviewID) }
	scope := a.tr("仅覆盖此文件。", "Overwrite only this file.")
	if batch {
		scope = a.tr("覆盖本批次内同一主机和跳板路由下符合条件的同名普通文件，包括后续扫描的子项。", "Overwrite eligible regular files in this batch on this host and jump route, including files found later.")
	}
	problem := ui.NewSignal("")
	a.show(&dialog{cancel: dismiss, build: func() {
		ui.Text(a.tr("确认覆盖文件", "Confirm overwrite")).Style(s.FontWeight(s.Bold), s.FontSize(15))
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Percent(60)), s.Shrink(1), s.Overflow(s.Scroll), s.Gap(6)).Children(func() {
			ui.Text(a.queueHost(t.Target))
			ui.Text(a.tr("来源", "Source") + " · " + fileText(t.Source))
			ui.Text(queueBytes(t.Size) + " · " + queueTimestamp(t.Modified))
			ui.Text(a.tr("目标", "Destination") + " · " + fileText(t.Destination))
			ui.Text(queueBytes(t.ExistingSize) + " · " + queueTimestamp(t.ExistingModified))
			ui.Text(scope).Style(s.FontWeight(s.Bold))
			ui.Text(a.tr("原内容将丢失。保留普通权限位，属主、组、ACL、扩展属性及硬链接关系可能变化。", "Original contents will be lost. Ordinary permissions are retained. Owner, group, ACLs, extended attributes and hard links may change.")).Style(s.TextColor(danger))
			ui.Text(problem).Style(s.TextColor(danger))
		})
		dialogButtons(ui.Row()).Style(s.Width(s.Fill), s.Gap(6), s.Justify(s.End)).Children(func() {
			ui.Button(a.tr("返回", "Back")).OnClick(func() { dismiss(); a.finish(); a.queueDetails(t.ID) })
			ui.PrimaryButton(a.tr("确认覆盖", "Confirm and overwrite")).OnClick(func() {
				if err := a.authorizeTask(t); err != nil {
					problem.Set(err.Error())
					return
				}
				if err := a.queue.Action(t.ID, "overwrite", t.ReviewID, batch); err != nil {
					problem.Set(err.Error())
					return
				}
				bump(a.fileRev)
				a.finish()
			})
		})
	}})
}

// Use a separate lease. This action cannot unblock a disconnected profile,
// resume another task, or borrow a browser channel.
func (a *app) compareTask(task transfer.Task) {
	if !a.currentRoute(task.Target) || a.closing {
		a.notice.Set(failure(a.tr("比对失败，档案已变更", "Comparison failed, profile changed")))
		return
	}
	p, _ := a.saved(task.Target.ID)
	prompts := a.prompts(a.data, p, "")
	target := a.liveRoute(task.Target)
	a.notice.Set(message{text: a.tr("正在完整比对 SHA-256…", "Comparing SHA-256…")})
	a.jobs.Go(func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		lease, err := a.filePool.Open(ctx, target, prompts)
		var same bool
		if err == nil {
			defer lease.Release()
			if lease.HostKey == "" || lease.HostKey != task.HostKey || lease.JumpKey != task.JumpKey {
				err = errors.New("file connection identity mismatch")
			} else {
				local, remoteName := task.Source, task.Destination
				if !task.Upload {
					local, remoteName = remoteName, local
				}
				same, err = transfer.CompareSHA256(ctx, lease.Client, local, remoteName)
			}
		}
		a.post(func() { a.comparisonResult(task, same, err) })
	})
}

func (a *app) comparisonResult(task transfer.Task, same bool, err error) {
	name := fileText(a.queueHost(task.Target)) + " · " + fileText(task.Destination)
	switch {
	case err != nil:
		a.addWarning(warning{taskID: task.ID, text: a.tr("SHA-256 比对失败", "SHA-256 comparison failed") + " · " + name + " · " + fileText(err.Error())})
	case !same:
		a.addWarning(warning{taskID: task.ID, text: a.tr("SHA-256 不同", "SHA-256 differs") + " · " + name})
	default:
		a.notice.Set(message{text: a.tr("SHA-256 相同", "SHA-256 matches") + " · " + name})
	}
}

func (a *app) clearFinished() {
	a.pollEdits(a.queue.Snapshot())
	a.queue.Clear()
	bump(a.fileRev)
}

func (a *app) openLocalFolder(dest string) {
	dir := filepath.Dir(dest)
	if !filepath.IsAbs(dir) || storage.ForeignPath(dir) {
		a.notice.Set(failure(a.tr("请先指定本机路径", "Choose a local path first")))
		return
	}
	a.jobs.Go(func() {
		err := checkFileDir(nil, dir)
		if err == nil {
			err = mygo.Shell.OpenPath(dir)
		}
		if err != nil {
			a.post(func() { a.notice.Set(failure(fileText(err.Error()))) })
		}
	})
}
