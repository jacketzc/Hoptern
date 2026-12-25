package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern"
	"github.com/jacketzc/Hoptern/internal/update"
)

// Only the native --package build enables automatic checks by default.
var releaseBuild string

type updateState struct {
	cache                string
	client               *update.Client
	ctx                  context.Context
	stop, cancelDownload context.CancelFunc
	revision             *ui.Signal[int]
	progress             *ui.Signal[string]
	release              *update.Release
	kind                 update.Kind
	checking, notify     bool
	path                 string
	err                  error
}

func (a *app) initUpdates() {
	u := &a.updates
	u.ctx, u.stop = context.WithCancel(context.Background())
	u.revision = ui.NewSignal(0)
	u.progress = ui.NewSignal("")
	u.client = update.New(a.storageDir(), u.cache, hoptern.Version(), releaseBuild == "true")
	if exe, err := os.Executable(); err == nil {
		u.kind = update.Detect(exe)
	}
	// A mounted test view has no native window or cache.
	if u.cache == "" {
		return
	}
	a.jobs.Go(func() {
		u.client.Cleanup()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-u.ctx.Done():
				return
			case <-timer.C:
				if r, err := u.client.Check(u.ctx, false); err == nil && r != nil {
					a.post(func() { a.offerUpdate(r) })
				}
				timer.Reset(time.Minute)
			}
		}
	})
}

func (a *app) offerUpdate(r *update.Release) {
	u := &a.updates
	if u.checking || u.cancelDownload != nil || !u.client.ShouldNotify(r) {
		return
	}
	if u.path != "" {
		if u.release.Version() == r.Version() {
			return
		}
		u.path = ""
	}
	u.release, u.err = r, nil
	a.refreshUpdateNotice()
}

func (a *app) refreshUpdateNotice() {
	u := &a.updates
	u.notify = u.client.ShouldNotify(u.release)
	bump(u.revision)
}

// A separate status control leaves the current notice and keyboard focus alone.
// Visibility follows the main window, including when hidden in the tray.
func (a *app) updateStatus() {
	u := &a.updates
	ui.Dynamic(func() {
		u.revision.Get()
		label := "v" + hoptern.Version()
		if u.release == nil || a.modal.Get() || a.notice.Get().kind == failed || (!u.notify && u.cancelDownload == nil && u.path == "") {
			ui.Text(label).Style(s.TextColor(muted))
			return
		}
		ui.Text(label+" → v"+u.release.Version()).Style(s.NoShrink(true), s.TextColor(accent), s.Cursor(s.CursorPointer)).Tooltip(a.tr("查看更新", "View update")).OnClick(a.updateDetails)
	})
}

func (a *app) checkForUpdates() {
	u := &a.updates
	if !u.checking && u.cancelDownload == nil {
		u.checking = true
		a.jobs.Go(func() {
			r, err := u.client.Check(u.ctx, true)
			a.post(func() {
				u.checking = false
				u.err = err
				// Keep a completed download paired with the release that
				// verified it until a successful check supersedes it.
				if u.path == "" || (err == nil && (r == nil || r.Version() != u.release.Version())) {
					u.release, u.path = r, ""
				}
				a.refreshUpdateNotice()
			})
		})
	}
	a.updateDetails()
}

func (a *app) updateError(err error) string {
	switch err {
	case update.ErrRelease:
		return a.tr("发布标签无效或非正式版", "Invalid or non-final release")
	case update.ErrPackage:
		return a.tr("此安装包缺失或尚未上传完成", "Package missing or upload incomplete")
	case update.ErrSource:
		return a.tr("安装包来源不受信任", "Untrusted release asset source")
	case update.ErrChecksum:
		return a.tr("SHA-256 缺失、冲突或校验失败", "SHA-256 missing, conflicting or incorrect")
	case update.ErrLength:
		return a.tr("文件大小不匹配", "Incorrect file size")
	case update.ErrCache:
		return a.tr("无法访问更新缓存", "Cannot access update cache")
	case update.ErrTimeout:
		return a.tr("连接 GitHub 超时", "GitHub request timed out")
	case update.ErrLimited:
		return a.tr("GitHub 已限流，请稍后再试", "GitHub rate limit reached. Try again later.")
	case update.ErrStore:
		return a.tr("无法保存本机更新设置", "Cannot save local update settings")
	case context.Canceled:
		return a.tr("下载已取消", "Download canceled")
	default:
		return a.tr("无法获取 GitHub 发布内容，请检查网络与代理", "GitHub request failed. Check the network and proxy.")
	}
}

func (a *app) updateDetails() {
	u := &a.updates
	a.show(&dialog{buttonsOnly: true, build: func() {
		ui.Text("Hoptern v" + hoptern.Version() + "   ·   " + runtime.GOOS + " / " + runtime.GOARCH).Style(s.FontSize(15))
		ui.Dynamic(func() {
			u.revision.Get()
			switch {
			case u.checking:
				ui.Text(a.tr("正在检查更新…", "Checking for updates…"))
				if u.path != "" {
					a.updatePackage()
				}
			case u.release != nil:
				a.updatePackage()
			case u.err == nil:
				ui.Text(a.tr("已是最新版本", "Hoptern is up to date"))
			}
			if !u.checking && u.err != nil {
				ui.Text(a.updateError(u.err)).Style(s.TextColor(danger))
			}
		})
		ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Button(a.tr("官方发布页", "Official release page")).OnClick(func() {
				page := projectHome + "/releases/latest"
				if u.release != nil {
					page = u.release.Page()
				}
				a.jobs.Go(func() {
					if mygo.Shell.OpenExternal(page) != nil {
						a.post(func() { a.notice.Set(failure(a.tr("无法打开发布页", "Could not open release page"))) })
					}
				})
			})
			ui.Box().Style(s.Grow(1))
			ui.Button(a.tr("关闭", "Close")).OnClick(a.finish).Focus()
		})
	}})
}

func (a *app) updatePackage() {
	u := &a.updates
	r := u.release
	ui.Text(a.tr("发现新版本 ", "New release ") + "v" + r.Version()).Style(s.TextColor(accent))
	if notes := r.Notes(a.language.Peek()); notes != "" {
		ui.Text(notes).Style(s.MaxHeight(180), s.Shrink(1), s.Overflow(s.Scroll))
	}
	if u.cancelDownload == nil && u.path == "" {
		ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			ui.Text(a.tr("选择软件包", "Choose package"))
			for _, k := range []update.Kind{update.Installed, update.Portable} {
				label := a.tr("安装版", "Installer")
				if k == update.Portable {
					label = a.tr("便携版", "Portable")
				}
				ui.Button(label).Disabled(k == u.kind).OnClick(func() { u.kind, u.err = k, nil; bump(u.revision) })
			}
		})
	}
	if u.kind != "" {
		ui.Text(r.Name(u.kind))
	}
	switch {
	case u.cancelDownload != nil:
		ui.Text(u.progress)
		ui.Button(a.tr("取消下载", "Cancel download")).OnClick(u.cancelDownload)
	case u.path != "":
		if u.kind == update.Portable {
			ui.Text(a.tr("已校验。退出后请手动解压至新目录。", "Verified. After quitting, extract into a new folder."))
		} else {
			ui.Text(a.tr("已校验。退出后请手动安装。", "Verified. Quit before installing manually."))
		}
		ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			ui.Button(a.tr("打开下载目录", "Open download folder")).OnClick(a.revealUpdate)
			ui.Button(a.tr("退出 Hoptern", "Quit Hoptern")).OnClick(func() { a.finish(); a.post(a.requestQuit) })
		})
	default:
		size, err := r.Package(u.kind)
		if u.kind != "" && err != nil {
			ui.Text(a.updateError(err)).Style(s.TextColor(danger))
		}
		ui.Text(a.tr("同源 SHA-256 仅校验完整性，不是独立签名。", "SHA-256 verifies integrity only. It is from the same source as the package.")).Style(s.TextColor(muted))
		ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			dismiss := func(err error) {
				if err != nil {
					u.err = err
					bump(u.revision)
					return
				}
				a.refreshUpdateNotice()
				a.finish()
			}
			ui.Button(a.tr("稍后提醒", "Remind in 24 hours")).OnClick(func() { dismiss(u.client.RemindLater()) })
			ui.Button(a.tr("跳过此版本", "Skip this version")).OnClick(func() { dismiss(u.client.Skip(r)) })
			if err == nil {
				ui.PrimaryButton(fmt.Sprintf(a.tr("下载 %.1f MiB", "Download %.1f MiB"), float64(size)/(1<<20))).OnClick(a.downloadUpdate)
			}
		})
	}
}

func (a *app) revealUpdate() {
	u := &a.updates
	path := u.path
	a.jobs.Go(func() {
		err := u.client.Reverify(u.ctx, path)
		a.post(func() {
			if u.path != path {
				return
			}
			if err != nil {
				u.path, u.err = "", err
				bump(u.revision)
			} else if runtime.GOOS == "windows" {
				a.revealLocal(path)
			} else if mygo.Shell.OpenPath(filepath.Dir(path)) != nil {
				a.notice.Set(failure(a.tr("无法打开下载目录", "Could not open download folder")))
			}
		})
	})
}

func (a *app) downloadUpdate() {
	u := &a.updates
	if u.cancelDownload != nil {
		return
	}
	ctx, cancel := context.WithCancel(u.ctx)
	u.cancelDownload, u.err = cancel, nil
	u.progress.Set(a.tr("准备下载…", "Preparing download…"))
	bump(u.revision)
	r, k := u.release, u.kind
	a.jobs.Go(func() {
		defer cancel()
		last := time.Time{}
		path, err := u.client.Download(ctx, r, k, func(n, total int64) {
			if time.Since(last) < 100*time.Millisecond && n < total {
				return
			}
			last = time.Now()
			a.post(func() {
				u.progress.Set(fmt.Sprintf("%.1f / %.1f MiB   ·   %d%%", float64(n)/(1<<20), float64(total)/(1<<20), n*100/total))
			})
		})
		a.post(func() {
			u.cancelDownload = nil
			u.path, u.err = path, err
			bump(u.revision)
		})
	})
}
