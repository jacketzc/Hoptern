package main

import (
	"bytes"
	"context"
	"image/color"
	"image/png"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/assets"
)

const trayID = "hoptern"

type desktopState struct {
	tray        *mygo.Tray
	supported   *ui.Signal[bool]
	cancelCheck context.CancelFunc
	offDisplays func()
}

func (a *app) traySupported() bool {
	return a.desktop.supported != nil && a.desktop.supported.Get()
}

func trayIcon() ([]byte, error) {
	data, err := assets.Files.ReadFile("brand/hoptern.svg")
	if err != nil {
		return nil, err
	}
	svg, err := ui.ParseSVG(data)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = png.Encode(&b, svg.Image(32, 32, color.Black))
	return b.Bytes(), err
}

func (a *app) showMainWindow() {
	a.w.Show()
	if a.w.IsMinimized() {
		a.w.Restore()
	}
	a.checkDisplay()
	a.w.Focus()
}

func (a *app) trayMenu() *mygo.Menu {
	item := func(label string, action func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) {
			a.post(func() {
				a.showMainWindow()
				if action != nil {
					action()
				}
			})
		}}
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		item(a.tr("显示主窗口", "Show main window"), nil),
		item(a.tr("查看传输", "View transfers"), a.openTransfers),
		item(a.mappingTitle(), func() { a.openMappings("") }),
		item(a.tr("退出", "Quit"), a.requestQuit),
	})
}

// syncTray runs on the UI thread, after the window and preferences are ready.
func (a *app) syncTray() {
	if a.w == nil || a.closing {
		return
	}
	d := &a.desktop
	if d.offDisplays == nil {
		d.offDisplays = mygo.Screen.OnDisplaysChanged(a.checkDisplay)
	}
	if !a.data.Settings.Tray {
		if d.tray != nil {
			if !a.w.IsVisible() {
				a.showMainWindow()
			}
			a.destroyTray()
		}
		return
	}
	if d.tray != nil {
		d.tray.SetMenu(a.trayMenu())
	} else {
		icon, err := trayIcon()
		if err == nil {
			d.tray, err = mygo.NewTray(mygo.TrayOptions{ID: trayID, Icon: icon, ToolTip: "Hoptern", Menu: a.trayMenu()})
		}
		if err != nil {
			a.notice.Set(failure(a.tr("无法创建托盘图标，关闭窗口将退出", "Tray unavailable. Closing the window will quit.")))
		} else {
			d.tray.OnClick(func() { a.post(a.showMainWindow) })
		}
		d.supported = ui.NewSignal(false)
	}
	a.checkTray()
}

func (a *app) destroyTray() {
	d := &a.desktop
	if d.cancelCheck != nil {
		d.cancelCheck()
		d.cancelCheck = nil
	}
	if d.tray != nil {
		d.tray.Destroy()
		d.tray = nil
	}
}

func (a *app) stopTray() {
	a.destroyTray()
	if a.desktop.offDisplays != nil {
		a.desktop.offDisplays()
		a.desktop.offDisplays = nil
	}
}

func (a *app) hideToTray() bool {
	p := a.data.Settings
	if !p.Tray || !p.HideOnClose || !a.traySupported() || a.desktop.tray == nil || !a.desktop.tray.Visible() {
		return false
	}
	a.w.Hide()
	a.checkTray()
	return true
}

// Tray.Visible alone does not mean a desktop panel accepted the icon. Probe
// when settings open or change. Only keep checking while the window is hidden,
// so loss of the notification area cannot strand the running application.
func (a *app) checkTray() {
	if a.w == nil || a.closing {
		return
	}
	d := &a.desktop
	if d.supported == nil {
		d.supported = ui.NewSignal(false)
	}
	if d.cancelCheck != nil {
		d.cancelCheck()
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancelCheck = cancel
	registered := d.tray != nil
	if a.data.Settings.Tray && !registered {
		d.supported.Set(false)
		return
	}
	go func() {
		// Both native backends register asynchronously. Allow the event
		// loop to dispatch the initial registration before checking it.
		if registered {
			select {
			case <-time.After(250 * time.Millisecond):
			case <-ctx.Done():
				return
			}
		}
		probe, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		result := make(chan bool, 1)
		go func() { result <- trayHost(probe, registered) }()
		ok := false
		select {
		case ok = <-result:
		case <-probe.Done():
		}
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			d.supported.Set(ok)
			if !registered {
				return
			}
			if !ok {
				if !a.w.IsVisible() {
					a.showMainWindow()
				}
				a.notice.Set(failure(a.tr("托盘不可用，关闭窗口将退出", "Tray unavailable. Closing the window will quit.")))
				return
			}
			if a.w.IsVisible() {
				return
			}
			time.AfterFunc(3*time.Second, func() {
				if ctx.Err() != nil {
					return
				}
				a.post(func() {
					if ctx.Err() == nil && !a.w.IsVisible() {
						a.checkTray()
					}
				})
			})
		})
	}()
}
