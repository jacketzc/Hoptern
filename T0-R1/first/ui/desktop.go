package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"image/color"
	"image/png"
	"log"
	"strings"
	"time"
)

//go:embed assets/hoptern.svg
var logo []byte

//go:embed assets/terminal.svg
var icon []byte

func desktop() {
	var win *mygo.Window
	var tray *mygo.Tray
	var tabs []*terminal.Terminal
	var host *echoHost
	n := map[string]int{"one": 1, "cycle": 20, "twenty": 20, "manual": 20}[*mode]
	if n > 0 {
		host = startHost()
		defer host.stop()
		for range n {
			t := host.open()
			tabs = append(tabs, t)
			defer t.Close()
		}
	}
	mygo.App.WhenReady(func() {
		brand := ui.MustParseSVG(logo)
		if *mode == "cycle" || *mode == "manual" {
			var buf bytes.Buffer
			must(png.Encode(&buf, brand.Image(32, 32, color.Black)))
			var err error
			tray, err = mygo.NewTray(mygo.TrayOptions{Icon: buf.Bytes(), ToolTip: "Hoptern T0", Menu: mygo.NewMenu([]*mygo.MenuItem{{Label: "Restore T0", Click: func(*mygo.MenuItem, *mygo.Window) { win.Show() }}})})
			log.Printf("tray=%t err=%v", tray != nil, err)
		}
		win = mygo.NewWindow(mygo.WindowOptions{Title: "Hoptern T0 Probe", Width: 1050, Height: 660, Content: ui.View(func() {
			c := ui.Current()
			theme := ui.NewSignal[*ui.Theme](nil)
			dialog := ui.NewSignal(false)
			tab := ui.NewSignal(0)
			files := ui.NewSignal(*mode == "table")
			status := ui.NewSignal("T0")
			data := ui.NewSignalFunc([]string{}, func(a, b []string) bool { return false })
			var table *ui.TableElement[string, string]
			cells := 0
			toggle := func() { files.Set(!files.Peek()) }
			ui.Themed(theme).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Row().Style(s.Gap(5)).Children(func() {
					ui.Icon(brand).Style(s.Width(26), s.Height(26))
					ui.Icon(ui.MustParseSVG(icon)).Style(s.Width(20), s.Height(20))
					ui.Button("Files").OnClick(toggle)
					if n > 0 {
						ui.Button("Tab").OnClick(func() { tab.Set((tab.Peek() + 1) % n) })
						ui.Button("18pt").OnClick(func() { tabs[tab.Peek()].SetFont(terminal.Font{Size: 24}) })
					}
					ui.MenuButton("Theme", func(m *ui.Menu) {
						m.Item("Dark").OnClick(func() { theme.Set(ui.DarkTheme()) })
						m.Item("Light").OnClick(func() { theme.Set(ui.LightTheme()) })
						m.Item("System").OnClick(func() { theme.Set(nil) })
					})
					ui.Button("Zoom").OnClick(func() {
						z := c.Zoom() + 0.25
						if z > 2 {
							z = 0.75
						}
						c.SetZoom(z)
					})
					ui.Button("Dialog").OnClick(func() { dialog.Set(true) })
					ui.Button("Exit").OnClick(func() { win.Close() })
				})
				ui.Dialog(dialog, func(p ui.Element) { p.Children(func() { ui.Button("OK").OnClick(func() { dialog.Set(false) }) }) })
				ui.Show(files, func() {
					ui.Split(ui.NewSignal(float32(420)), func() {
						table = ui.Table(data, func(v string) string { return v }, []ui.TableColumn{{Title: "Local"}, {Title: "Index"}}, func(v string, col int) {
							cells++
							if col == 0 {
								ui.Text(v)
							} else {
								ui.Text(v[5:])
							}
						}).SelectMany(ui.NewSet[string]()).DragRows(func(idx []int) any { return len(idx) }).Style(s.Grow(1))
					}, func() {
						ui.Tree([]string{"Remote"}, func(v string) string { return v }, func(v string) []string {
							if v == "Remote" {
								return []string{"child"}
							}
							return nil
						}, func(v string, r ui.TreeRow) { ui.Text(v) }).Style(s.Height(100))
						ui.Box().Style(s.Grow(1), s.Background(s.Palette.Surface)).OnDrop(func(count int, _ ui.Point) {
							status.Set(fmt.Sprintf("copy %d", count))
							log.Printf("internal child copy intent count=%d", count)
						}).OnDataDrop(transfer.DropOptions{Formats: []transfer.Format{transfer.FileList}, Operations: transfer.Copy}, func(d transfer.Drop) {
							paths, e := d.Data.Files()
							log.Printf("system child copy intent count=%d ok=%t", len(paths), e == nil)
							status.Set(fmt.Sprintf("drop %d", len(paths)))
						}).Children(func() { ui.Text("Remote / child (copy intent only)") })
					}).Style(s.Grow(1))
				}, func() {
					for i, t := range tabs {
						ui.Show(func() bool { return tab.Get() == i }, func() {
							terminal.View(t).Style(s.Grow(1), s.Width(s.Fill)).Focus()
						})
					}
				})
				ui.Text(func() string { return fmt.Sprintf("%s   tab %d   zoom %.2f", status.Get(), tab.Get()+1, c.Zoom()) })
			})
			if *mode == "cycle" || *mode == "table" || *mode == "manual" {
				go func() { list := rows(); c.Post(func() { data.Set(list) }) }()
			}
			ui.OnFrame(func(f ui.Frame) bool { log.Printf("FRAME scale=%.2f", c.Scale().Get()); return false })
			if *mode == "manual" {
				return
			}
			if *mode == "cycle" {
				for i, t := range tabs {
					c.After(time.Duration(300+i*120)*time.Millisecond, func() { tab.Set(i); t.Send([]byte(fmt.Sprintf("mark-%02d", i))) })
				}
				c.After(2800*time.Millisecond, func() {
					count := 0
					for i, t := range tabs {
						if strings.Contains(t.Text(), fmt.Sprintf("mark-%02d", i)) {
							count++
						}
					}
					log.Printf("tab echo=%d/%d", count, n)
					theme.Set(ui.DarkTheme())
					tabs[0].Send([]byte("hidden-input"))
				})
				for i, z := range []float32{.75, .9, 1, 1.1, 1.25, 1.5, 1.75, 2, 1} {
					c.After(time.Duration(3100+160*i)*time.Millisecond, func() { c.SetZoom(z); log.Printf("zoom=%.2f", c.Zoom()) })
				}
				c.After(4700*time.Millisecond, func() { theme.Set(ui.LightTheme()); tabs[n-1].SetFont(terminal.Font{Size: 24}); dialog.Set(true) })
				c.After(5100*time.Millisecond, func() {
					dialog.Set(false)
					theme.Set(nil)
					tab.Set(0)
					log.Printf("hidden echo=%t", strings.Contains(tabs[0].Text(), "hidden-input"))
				})
				c.After(5500*time.Millisecond, func() { files.Set(true) })
				c.After(7200*time.Millisecond, func() {
					if tray != nil {
						win.Hide()
						log.Printf("hidden=%t", !win.IsVisible())
						tabs[0].Send([]byte("trayecho"))
						time.AfterFunc(400*time.Millisecond, func() { win.Show() })
					}
				})
				c.After(8200*time.Millisecond, func() {
					log.Printf("visible=%t tray echo=%t", win.IsVisible(), strings.Contains(tabs[0].Text(), "trayecho"))
				})
			}
			if *mode == "cycle" || *mode == "table" {
				for i, row := range []int{50000, 99999, 0} {
					c.After(time.Duration(5900+i*350)*time.Millisecond, func() {
						if table != nil {
							table.Rows.ScrollTo(row, s.Center)
							log.Printf("scroll=%d rows=%d cells=%d", row, len(data.Peek()), cells)
						}
					})
				}
			}
			c.After(9*time.Second, func() { log.Printf("exit cells=%d", cells); win.Close() })
		})})
		win.OnClosed(func() {
			if tray != nil {
				tray.Destroy()
			}
			mygo.App.Quit()
		})
	})
	must(mygo.App.Run())
	log.Print("event loop exited")
}
