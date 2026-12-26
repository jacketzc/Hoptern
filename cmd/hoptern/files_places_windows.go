package main

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

func (a *app) platformPlaces(m *ui.Menu, t *tab, p *filePane) {
	if p.remote {
		return
	}
	m.Item(a.tr("此电脑", "This PC")).OnClick(func() { a.chooseDrive(t, p) })
	for _, folder := range []struct {
		label string
		id    *windows.KNOWNFOLDERID
	}{
		{a.tr("桌面", "Desktop"), windows.FOLDERID_Desktop},
		{a.tr("下载", "Downloads"), windows.FOLDERID_Downloads},
		{a.tr("文档", "Documents"), windows.FOLDERID_Documents},
		{a.tr("用户目录", "User folder"), windows.FOLDERID_Profile},
	} {
		m.Item(folder.label).OnClick(func() {
			rev, ctx := p.rev, t.files.ctx
			a.jobs.Go(func() {
				dir, err := windows.KnownFolderPath(folder.id, windows.KF_FLAG_DONT_VERIFY)
				a.post(func() {
					if ctx.Err() != nil || a.current.Peek() != t || p.rev != rev {
						return
					}
					if err != nil {
						p.status.Set(err.Error())
						return
					}
					a.readFiles(t, p, dir)
				})
			})
		})
	}
	m.Item(a.tr("网络路径 (UNC)…", "Network path (UNC)…")).OnClick(func() {
		a.fileInput(a.tr("网络共享", "Network share")+" · "+`\\server\share`, `\\`, func(dir string) {
			if !validShare(dir) {
				a.notice.Set(failure(a.tr("请输入服务器和共享名", "Enter a server and share name")))
				return
			}
			a.readFiles(t, p, dir)
		})
	})
}

func validShare(name string) bool {
	if !strings.HasPrefix(name, `\\`) {
		return false
	}
	parts := strings.SplitN(name[2:], `\`, 3)
	return len(parts) >= 2 && filePaths(false).ValidName(parts[0]) && filePaths(false).ValidName(parts[1])
}

func accessibleDrives(mask uint32, available func(string) bool) []string {
	var drives []string
	for letter := 'A'; letter <= 'Z'; letter++ {
		name := string(letter) + `:\`
		if mask&1 != 0 && available(name) {
			drives = append(drives, name)
		}
		mask >>= 1
	}
	return drives
}

// Probing mapped or removable drives can block. Do this on demand and
// never pass a pseudo-folder to the transfer queue or location history.
func (a *app) chooseDrive(t *tab, p *filePane) {
	drives := ui.NewSignalFunc[[]string](nil, nil)
	status := ui.NewSignal(a.tr("正在检查磁盘…", "Checking drives…"))
	ctx := t.files.ctx
	a.show(&dialog{ctx: ctx, build: func() {
		ui.Text(a.tr("此电脑", "This PC")).Style(s.FontWeight(s.Bold))
		ui.Text(status)
		dialogButtons(ui.Row()).Style(s.Wrap(true), s.Gap(6), s.Width(s.Fill)).Children(func() {
			ui.Dynamic(func() {
				for _, name := range drives.Get() {
					ui.Button(name).OnClick(func() {
						a.finish()
						if a.current.Peek() == t && ctx.Err() == nil {
							a.readFiles(t, p, name)
						}
					})
				}
			})
		})
		a.actions(func() {})
	}})
	a.jobs.Go(func() {
		mask, err := windows.GetLogicalDrives()
		names := accessibleDrives(mask, func(name string) bool {
			if ctx.Err() != nil {
				return false
			}
			dir, err := openLocalEntry(name, true)
			if err != nil {
				return false
			}
			return dir.Close() == nil
		})
		a.post(func() {
			switch {
			case err != nil:
				status.Set(err.Error())
			case len(names) == 0:
				status.Set(a.tr("暂无可访问磁盘", "No accessible drives"))
			default:
				status.Set(a.tr("选择磁盘", "Choose a drive"))
				drives.Set(names)
			}
		})
	})
}
