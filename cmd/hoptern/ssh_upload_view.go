package main

import (
	"fmt"
	"path"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func (a *app) uploadPreview(t *tab, compact func() bool) {
	f := t.files
	ui.DynamicOn(f.upload.Get, func(u *sshUpload) {
		if u == nil {
			return
		}
		ui.DynamicOn(u.revision.Get, func(revision int) {
			denied := ""
			if u.retry != nil {
				denied = a.tr("写入被拒绝。请选择其他目录并确认新任务，原失败任务保留。", "Write denied. Choose another folder and confirm a new task. The failed task is kept.")
			}
			ui.Column().Style(s.Width(s.Fill), s.Background(side), s.Padding(6), s.Gap(3), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					label := fmt.Sprintf(a.tr("上传 %d 项", "Upload %d items"), len(u.paths))
					if len(u.paths) == 1 {
						label = a.tr("上传 1 项", "Upload 1 item")
					}
					if u.origin != nil {
						label += " · " + fileText(u.origin.title())
					}
					reason := strings.TrimSpace(strings.Join([]string{u.problem, u.note, denied}, "\n"))
					review := func() bool { return reason != "" && compact() }
					confirm := a.tr("确认上传", "Confirm upload")
					ui.Text(func() string {
						if review() {
							return reason
						}
						return label
					}).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontWeight(s.Bold)).Tooltip(label)
					ui.Button(a.tr("取消", "Cancel")).OnClick(func() {
						if f.upload.Peek() == u {
							f.upload.Set(nil)
						}
					})
					ui.PrimaryButton(func() string {
						if review() {
							return a.tr("核对上传…", "Review upload…")
						}
						return confirm
					}).Disabled(func() bool {
						return u.checking || len(u.sources) == 0 || u.target.path == "" || u.target.path != f.remote.address.Get() ||
							u.retry != nil && path.Dir(u.retry.Destination) == u.target.path
					}).OnClick(func() {
						submit := func() { a.confirmUploadDrop(t, u, revision) }
						if review() {
							a.ask(reason+"\n"+a.tr("目标", "Destination")+" · "+fileText(u.target.path)+"\n"+label, confirm, submit, nil)
							return
						}
						submit()
					})
				})
				ui.Column().Style(s.Width(s.Fill), s.MaxHeight(48), s.Overflow(s.Scroll)).Children(func() {
					for i, name := range u.paths {
						info := ""
						if i < len(u.sources) {
							info = queueBytes(u.sources[i].Size())
							if u.sources[i].IsDir() {
								info = a.tr("目录", "Folder")
							}
							info += " · "
						}
						ui.Text(info+fileText(name)).Style(s.NoShrink(true), s.Width(s.Fill))
					}
				})
				dir := a.tr("请在远程栏选择目录", "Choose a folder in the remote pane")
				if u.target.path != "" {
					dir = fileText(u.target.path)
				}
				ui.Text(a.tr("目标", "Destination")+" · "+dir).Style(s.Width(s.Fill), s.SingleLine(true), s.TextColor(accent)).Tooltip(dir)
				if u.retry != nil {
					ui.Text(denied).Style(s.TextColor(danger))
				}
				if u.note != "" {
					ui.Text(u.note).Style(s.TextColor(fg))
				}
				if u.problem != "" {
					ui.Text(u.problem).Style(s.TextColor(danger))
				}
			})
		})
	})
}

func writeDenied(task transfer.Task) bool {
	return task.Upload && task.State == transfer.Failed && task.Reason == transfer.UploadDenied && task.ExpectedDigest == ""
}

func (a *app) chooseUploadFolder(task transfer.Task) {
	current, ok := a.queueFind(task.ID)
	if !ok || !writeDenied(current) || current.Request != task.Request || !a.currentRoute(task.Target) {
		a.notice.Set(failure(a.tr("任务或连接已变更，请重新检查", "Task or connection changed. Check again.")))
		return
	}
	a.previewUpload(&sshUpload{route: task.Target, paths: []string{task.Source}, hint: path.Dir(task.Destination), retry: &task})
}
