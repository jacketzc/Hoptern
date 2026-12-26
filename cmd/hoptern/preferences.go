package main

import (
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

type command struct{ id, zh, en, key string }

var commands = slices.Concat([]command{
	{"new", "新建连接", "New connection", "Ctrl+Shift+N"},
	{"quick", "快速连接", "Quick connect", "Ctrl+Shift+Q"},
	{"local", "本地终端", "Local terminal", "Ctrl+Shift+L"},
	{"duplicate", "复制当前会话", "Duplicate session", "Ctrl+Shift+T"},
	{"close", "关闭标签", "Close tab", "Ctrl+Shift+W"},
	{"find", "终端查找", "Terminal find", "Ctrl+Shift+F"},
	{"tree", "查找连接", "Find connection", "Ctrl+K"},
	{"next", "切换标签", "Next tab", "Ctrl+Tab"},
	{"in", "放大界面", "Zoom in", "Ctrl+="},
	{"out", "缩小界面", "Zoom out", "Ctrl+-"},
	{"reset", "恢复界面", "Reset zoom", "Ctrl+0"},
}, paneCommands, gitBashCommands)

// These bindings only apply while a file list has focus.
var fileCommands = []command{
	{"transfer", "上传 / 下载", "Transfer", "Ctrl+Enter"},
	{"refresh", "刷新", "Refresh", "F5"},
	{"parent", "上级目录", "Parent", "Alt+Up"},
	{"back", "后退", "Back", "Alt+Left"},
	{"forward", "前进", "Forward", "Alt+Right"},
	{"hidden", "显示隐藏项", "Hidden files", "Ctrl+H"},
	{"address", "地址栏", "Address", "Ctrl+L"},
	{"filter", "筛选", "Filter", "Ctrl+F"},
	{"delete", "删除", "Delete", "Delete"},
	{"rename", "重命名", "Rename", "F2"},
	{"properties", "属性", "Properties", "Alt+Enter"},
	{"mkdir", "新建文件夹", "New folder", "Ctrl+Shift+N"},
	{"move", "移动", "Move", "F6"},
}
var allCommands = slices.Concat(commands, fileCommands)

func binding(keys map[string]string, cmd command) ui.KeyShortcut {
	if paneCommand(cmd.id) {
		return paneBinding(keys, cmd)
	}
	raw := keys[cmd.id]
	if raw == "" {
		raw = cmd.key
	}
	key, err := ui.ParseKeyShortcut(raw)
	if err != nil {
		key, _ = ui.ParseKeyShortcut(cmd.key)
	}
	return key
}

func (a *app) keyText(id string) string {
	for _, cmd := range allCommands {
		if cmd.id == id {
			return binding(a.data.Settings.Keys, cmd).String()
		}
	}
	return ""
}

func validateKeys(keys map[string]string) error {
	seen := map[ui.KeyShortcut]bool{}
	for _, cmd := range commands {
		k := binding(keys, cmd)
		if (paneCommand(cmd.id) || cmd.key == "") && k.IsZero() && keys[cmd.id] == "" {
			continue
		}
		reserved := k.Mods == ui.Ctrl && (k.Key == ui.KeyC || k.Key == ui.KeyD || k.Key == ui.KeyZ) || k.Mods == ui.Ctrl|ui.Shift && (k.Key == ui.KeyC || k.Key == ui.KeyV || k.Key == ui.KeyEqual)
		if k.IsZero() || k.Mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 || seen[k] || reserved {
			return errors.New("shortcut conflict")
		}
		for _, b := range terminal.DefaultKeybinds() {
			if k.Mods == b.Mods && k.Key == b.Key && k.Key != ui.KeyMinus && k.Key != ui.Key0 && k.Key != ui.KeyEqual {
				return errors.New("terminal shortcut conflict")
			}
		}
		seen[k] = true
	}
	// Retain the alternate navigation keys that predate custom file bindings.
	seen = map[ui.KeyShortcut]bool{{Key: ui.KeyBackspace}: true, {Key: ui.KeyF7}: true, {Mods: ui.Ctrl, Key: ui.KeyR}: true}
	for _, cmd := range fileCommands {
		k := binding(keys, cmd)
		if k.IsZero() || seen[k] || k.Mods&^ui.Shift == 0 && k.Key != ui.KeyDelete && (k.Key < ui.KeyF1 || k.Key > ui.KeyF12) {
			return errors.New("file shortcut conflict")
		}
		seen[k] = true
	}
	return nil
}

// Window shortcuts still run after a click on empty space clears focus.
// Terminal views dispatch before encoding a key. MyGo only invokes this
// fallback for keys the focused control has not consumed.
func (a *app) windowShortcuts() {
	ui.Dynamic(func() {
		a.treeRev.Get()
		for _, cmd := range commands {
			k := binding(a.data.Settings.Keys, cmd)
			if k.IsZero() {
				continue
			}
			ui.Shortcut(k.Mods, k.Key, func() { a.shortcut(k.Mods, k.Key) })
		}
		if a.data.Settings.CloseWithCtrlW {
			ui.Shortcut(ui.Ctrl, ui.KeyW, func() { a.shortcut(ui.Ctrl, ui.KeyW) })
		}
		ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyEqual, func() { a.shortcut(ui.Ctrl|ui.Shift, ui.KeyEqual) })
	})
}

func (a *app) shortcut(mods ui.Modifiers, key ui.Key) bool {
	e := ui.KeyEvent{Mods: mods, Key: key, Repeat: a.c.ShortcutRepeated()}
	if down := a.terminalEnter.lastDown; down.Key == key {
		e.Code = down.Code
	}
	return a.dispatchShortcut(e, false)
}

func (a *app) dispatchShortcut(e ui.KeyEvent, composing bool) bool {
	mods, key := e.Mods, e.Key
	if a.openMenus > 0 || a.modal.Peek() || a.closing || a.sidebar.Peek() && a.search.FocusWithin() {
		return false
	}
	t := a.current.Peek()
	if t != nil && t.files != nil {
		for _, p := range []*filePane{t.files.local, t.files.remote} {
			if p.addressBox.FocusWithin() || p.filterBox.FocusWithin() {
				return false
			}
		}
	}
	if t != nil && t.find != nil && t.find.Peek() && !t.view.FocusWithin() {
		return false
	}
	if key == ui.KeyK && mods == ui.Ctrl && a.data.Settings.TerminalCtrlK && t != nil && t.term != nil && t.view.FocusWithin() {
		return false
	}
	if key == ui.KeyEqual && mods == ui.Ctrl|ui.Shift {
		a.zoom(1)
		return true
	}
	if key == ui.KeyW && mods == ui.Ctrl && a.data.Settings.CloseWithCtrlW {
		return a.closeShortcut(t, e, composing)
	}
	for _, cmd := range commands {
		k := binding(a.data.Settings.Keys, cmd)
		if k.IsZero() || k.Key != key || k.Mods != mods {
			continue
		}
		switch cmd.id {
		case "new":
			a.editor(profile.Profile{})
		case "quick":
			a.quickDialog()
		case "local":
			a.localTerminal()
		case "gitBash":
			a.gitBashTerminal()
		case "duplicate":
			if t != nil {
				a.reopen(t, false)
			}
		case "close":
			return a.closeShortcut(t, e, composing)
		case "find":
			if t != nil && t.term != nil {
				t.openFind()
			}
		case "tree":
			a.find()
		case "next":
			if len(a.tabs) > 0 {
				a.selectTab(a.tabs[(slices.Index(a.tabs, t)+1)%len(a.tabs)])
			}
		case "in":
			a.zoom(1)
		case "out":
			a.zoom(-1)
		case "reset":
			a.zoom(0)
		default:
			return a.runPaneCommand(cmd.id, t)
		}
		return true
	}
	return false
}

func (a *app) settings() {
	a.checkTray()
	pref := a.data.Settings
	restore, tray, hide := ui.NewSignal(pref.RestoreWindow), ui.NewSignal(pref.Tray), ui.NewSignal(pref.HideOnClose)
	autoUpdates := ui.NewSignal(a.updates.client.Automatic())
	local, remoteDir, editor := ui.NewSignal(pref.FileLocalDir), ui.NewSignal(pref.FileRemoteDir), ui.NewSignal(pref.Editor)
	openLocal := ui.NewSignal(!pref.DoubleClickUpload)
	hidden, edit := ui.NewSignal(pref.ShowHidden), ui.NewSignal(pref.DoubleClickEdit)
	global, host, rate := number(pref.GlobalTransfers), number(pref.HostTransfers), ui.NewSignal(strconv.FormatInt(pref.RateLimit, 10))
	modes := []string{"batch", "file", "off"}
	labels := []string{a.tr("仅批次", "Batch only"), a.tr("每个文件", "Each file"), a.tr("关闭", "Off")}
	notify := ui.NewSignal(labels[max(0, slices.Index(modes, pref.Notifications))])
	lang := ui.NewSignal(map[bool]string{true: "中文", false: "English"}[pref.Language == "zh"])
	themes := a.themeLabels()
	theme := ui.NewSignal(themes[a.themeIndex()])
	layout := ui.NewSignal(layoutIslands)
	if pref.WorkspaceLayout == layoutClassic {
		layout.Set(layoutClassic)
	}
	zoom, points := number(pref.Zoom), number(pref.Points)
	args := ui.NewSignal("")
	if len(pref.LocalArgs) > 0 {
		b, _ := json.Marshal(pref.LocalArgs)
		args.Set(string(b))
	}
	shell, dir := ui.NewSignal(pref.LocalShell), ui.NewSignal(pref.LocalDir)
	gitBash := ui.NewSignal(pref.GitBashPath)
	copySel, right, ctrlK := ui.NewSignal(pref.CopySelection), ui.NewSignal(pref.RightPaste), ui.NewSignal(pref.TerminalCtrlK)
	enterCopy, history := ui.NewSignal(pref.EnterCopy), number(pref.HistoryMiB)
	ctrlW := ui.NewSignal(pref.CloseWithCtrlW)
	timeout, keepalive := optionalNumber(pref.Timeout), optionalNumber(pref.Keepalive)
	term := terminalForm(pref.Terminal)
	alg := algorithms(pref.Algorithms, false)
	keys := map[string]*ui.Signal[ui.KeyShortcut]{}
	for _, cmd := range allCommands {
		keys[cmd.id] = ui.NewSignal(binding(pref.Keys, cmd))
	}
	page, problem := ui.NewSignal(0), ui.NewSignal("")
	a.show(&dialog{form: true, build: func() {
		a.formHeader(a.tr("偏好设置", "Preferences"), "settings", page, a.tr("常规", "General"), a.tr("终端", "Terminal"), "SSH", a.tr("文件", "Files"), a.tr("传输", "Transfers"), a.tr("快捷键", "Shortcuts"))
		formPages(page, func(n int) {
			switch n {
			case 0:
				for _, item := range []struct {
					label   string
					v       *ui.Signal[string]
					options []string
				}{
					{a.tr("语言", "Language"), lang, []string{"中文", "English"}}, {a.tr("界面主题", "Theme"), theme, themes},
					{a.tr("工作区布局", "Workspace layout"), layout, []string{layoutIslands, layoutClassic}},
					{a.tr("界面缩放 %", "UI zoom %"), zoom, []string{"75", "90", "100", "110", "125", "150", "175", "200"}},
				} {
					formRow(item.label, func() { ui.Select(item.v, item.options).Style(formControl(), s.Width(s.Fill)) })
				}
				formRuleLine()
				formRow("", func() {
					ui.Checkbox(restore, a.tr("启动时恢复窗口和布局", "Restore window and layout on startup"))
				})
				formRow("", func() {
					ui.Checkbox(autoUpdates, a.tr("在此设备上自动检查 GitHub 更新", "Automatically check GitHub for updates on this device"))
				})
				ui.Dynamic(func() {
					enabled := a.traySupported()
					formRow("", func() { ui.Checkbox(tray, a.tr("启用系统托盘", "Enable system tray")).Disabled(!enabled) })
					formRow("", func() {
						ui.Checkbox(hide, a.tr("关闭窗口时隐藏到托盘", "Hide to tray when closing the window")).Disabled(func() bool { return !enabled || !tray.Get() })
					})
					if !enabled {
						ui.Text(a.tr("托盘不可用。关闭窗口将进入退出流程。", "Tray unavailable. Closing the window will quit the app.")).Style(s.TextColor(formHint))
					}
				})
			case 1:
				formField(a.tr("本地 Shell", "Local shell"), shell).Placeholder(a.tr("默认或绝对路径", "Default or absolute path"))
				formField(a.tr("参数 (JSON)", "Args (JSON)"), args).Placeholder(`["--login", "-i"]`)
				formField(a.tr("初始目录", "Start in"), dir).Placeholder(a.tr("主目录", "Home directory"))
				a.gitBashSettings(gitBash)
				formRow(a.tr("字号", "Font size"), func() {
					ui.Select(points, fontSizes()).Style(formControl(), s.Width(212))
					ui.Text("pt").Style(s.TextColor(formHint))
				})
				a.terminalEditor(term, points)
				a.historyField(history)
				formRow("", func() {
					ui.Checkbox(enterCopy, a.tr("按 Enter 或 Shift+Enter 复制选中文本", "Copy selection with Enter or Shift+Enter"))
				})
				formRow("", func() { ui.Checkbox(copySel, a.tr("选中即复制", "Copy on selection")) })
				formRow("", func() {
					ui.Checkbox(right, a.tr("右键粘贴，Shift+右键打开菜单", "Right-click to paste, Shift+right-click for menu"))
				})
			case 2:
				a.timers(timeout, keepalive, true)
				formRuleLine()
				a.algorithmEditor(alg, true)
			case 3:
				formField(a.tr("本地目录", "Local folder"), local).Placeholder(a.tr("默认使用上次位置", "Last location by default"))
				formField(a.tr("远程目录", "Remote folder"), remoteDir).Placeholder(a.tr("绝对路径，如 /srv", "Absolute path, e.g. /srv"))
				formRow("", func() { ui.Checkbox(hidden, a.tr("默认显示隐藏项", "Show hidden files by default")) })
				formRuleLine()
				formRow("", func() {
					ui.Checkbox(openLocal, a.tr("双击本地文本文件时打开（默认上传）", "Open local text files on double-click (default is upload)"))
				})
				formRow("", func() {
					ui.Checkbox(edit, a.tr("双击远程文件时编辑（默认下载）", "Edit remote files on double-click (default is download)"))
				})
				formField(a.tr("远程编辑器", "Remote editor"), editor).Placeholder(a.tr("可信程序绝对路径，留空使用系统文本编辑器", "Trusted executable path or blank for system text editor"))
				ui.Text(a.tr("自动回传须单独授权，重启后失效。", "Automatic upload requires separate approval and expires on restart.")).Style(s.TextColor(formHint))
			case 4:
				unitField(a.tr("全局并发", "Global limit"), global, "4", "1–64", nil)
				unitField(a.tr("单主机并发", "Per host"), host, "2", "1–64", nil)
				unitField(a.tr("限速", "Speed limit"), rate, "0", a.tr("字节/秒", "bytes/s"), func() string { return a.tr("0 不限速", "0 for unlimited") })
				formRow(a.tr("完成通知", "Notify"), func() { ui.Select(notify, labels).Style(formControl(), s.Width(s.Fill)) })
				ui.Text(a.tr("降低并发不会中止正在传输的文件。", "Lower limits let active transfers finish.")).Style(s.TextColor(formHint))
			case 5:
				formRow("", func() { ui.Checkbox(ctrlK, a.tr("终端优先接收 Ctrl+K", "Send Ctrl+K to focused terminal")) })
				a.ctrlWPreference(ctrlW)
				ui.Button(a.tr("恢复默认", "Restore defaults")).OnClick(func() {
					for _, cmd := range allCommands {
						keys[cmd.id].Set(binding(nil, cmd))
					}
					ctrlK.Set(false)
					ctrlW.Set(false)
				})
				for _, cmd := range allCommands {
					if cmd.id == "transfer" {
						formRuleLine()
						ui.Text(a.tr("文件列表 · 另支持 Ctrl+R 刷新、退格键上级、F7 新建文件夹", "File lists · also Ctrl+R to refresh, Backspace for parent, F7 for a new folder")).Style(s.TextColor(formHint))
					}
					formRow(a.tr(cmd.zh, cmd.en), func() { ui.ShortcutRecorder(keys[cmd.id]).Style(s.Width(190)) })
				}
			}
		})
		formFooter(func() {
			ui.Text(problem).Tooltip(problem).Style(s.Grow(1), s.Width(54), s.SingleLine(true), s.TextColor(danger))
			a.cancelButton()
			primaryAction(a.tr("应用", "Apply")).OnClick(func() {
				pref.RestoreWindow, pref.Tray, pref.HideOnClose = restore.Peek(), tray.Peek(), tray.Peek() && hide.Peek()
				pref.FileLocalDir, pref.FileRemoteDir, pref.Editor = local.Peek(), remoteDir.Peek(), editor.Peek()
				if pref.FileRemoteDir != "" && !path.IsAbs(pref.FileRemoteDir) || pref.FileLocalDir != "" && !filepath.IsAbs(pref.FileLocalDir) || pref.Editor != "" && !validEditor(pref.Editor) || strings.ContainsRune(pref.FileRemoteDir+pref.FileLocalDir+pref.Editor, 0) {
					problem.Set(a.tr("请检查文件目录或编辑器的绝对路径", "Check absolute paths in Files"))
					return
				}
				pref.DoubleClickUpload = !openLocal.Peek()
				pref.ShowHidden, pref.DoubleClickEdit = hidden.Peek(), edit.Peek()
				pref.GlobalTransfers, _ = strconv.Atoi(strings.TrimSpace(global.Peek()))
				pref.HostTransfers, _ = strconv.Atoi(strings.TrimSpace(host.Peek()))
				limit, err := strconv.ParseInt(strings.TrimSpace(rate.Peek()), 10, 64)
				pref.RateLimit = limit
				pref.Notifications = modes[slices.Index(labels, notify.Peek())]
				if err != nil || !pref.ValidExperience() {
					problem.Set(a.tr("并发应为 1–64，限速应为非负整数", "Use 1–64 transfers and a non-negative speed"))
					return
				}
				pref.Keys = map[string]string{}
				// Keep an imported Windows binding when this platform has no recorder for it.
				if raw, ok := a.data.Settings.Keys["gitBash"]; ok && keys["gitBash"] == nil {
					pref.Keys["gitBash"] = raw
				}
				for _, cmd := range allCommands {
					key := keys[cmd.id].Peek()
					if key.IsZero() && !paneCommand(cmd.id) && cmd.key != "" {
						problem.Set(a.tr("快捷键不能为空", "Shortcut required"))
						return
					}
					pref.Keys[cmd.id] = key.Accelerator()
				}
				pref.CloseWithCtrlW = ctrlW.Peek()
				if validateSettingsKeys(pref) != nil {
					problem.Set(a.tr("快捷键冲突或保留按键", "Shortcut conflict or reserved key"))
					return
				}
				pref.Timeout, pref.Keepalive = optionalValue(timeout, 86400), optionalValue(keepalive, 86400)
				pref.Algorithms = alg.values.Peek()
				if err := remote.Validate(destination(profile.Data{Settings: pref}, profile.Profile{Host: "fixture.invalid", User: "test", Port: 22})); err != nil {
					problem.Set(err.Error())
					return
				}
				var ok bool
				pref.HistoryMiB, ok = parseHistoryMiB(history.Peek())
				if !ok {
					page.Set(1)
					problem.Set(a.tr("滚动历史须为 1–500 MiB 的整数", "Use a whole number from 1 to 500 MiB for scrollback"))
					return
				}
				pref.EnterCopy = enterCopy.Peek()
				pref.Terminal, ok = term.read()
				if !ok {
					problem.Set(a.tr("请检查行高", "Check line height"))
					return
				}
				var params []string
				if v := strings.TrimSpace(args.Peek()); v != "" && (!strings.HasPrefix(v, "[") || json.Unmarshal([]byte(v), &params) != nil || slices.ContainsFunc(params, func(v string) bool { return strings.ContainsRune(v, 0) })) {
					problem.Set(a.tr("参数应为 JSON 字符串数组", "Enter arguments as a JSON array of strings"))
					return
				}
				pref.LocalArgs = params
				pref.LocalShell, pref.LocalDir = shell.Peek(), dir.Peek()
				pref.GitBashPath = gitBash.Peek()
				pref.CopySelection, pref.RightPaste, pref.TerminalCtrlK = copySel.Peek(), right.Peek(), ctrlK.Peek()
				pref.Language = map[bool]string{true: "zh", false: "en"}[lang.Peek() == "中文"]
				pref.Theme = themeModes[max(0, slices.Index(themes, theme.Peek()))]
				pref.WorkspaceLayout = layout.Peek()
				pref.Zoom, _ = strconv.Atoi(zoom.Peek())
				pref.Points, _ = strconv.Atoi(points.Peek())
				if autoUpdates.Peek() != a.updates.client.Automatic() {
					if err := a.updates.client.SetAutomatic(autoUpdates.Peek()); err != nil {
						problem.Set(a.updateError(err))
						return
					}
					a.refreshUpdateNotice()
				}
				for _, t := range a.tabs {
					if pref.Points != a.data.Settings.Points && t.p.Terminal.Points == 0 {
						t.points = pref.Points
					}
				}
				a.finish()
				a.data.Settings = pref
				a.preferences()
				a.save()
			})
		})
	}})
}

func (a *app) fontFor(t *tab) terminal.Font {
	pref, over := a.data.Settings.Terminal, t.p.Terminal
	if over.Family != "" {
		pref.Family = over.Family
	}
	if over.LineHeight > 0 {
		pref.LineHeight = over.LineHeight
	}
	return terminal.Font{Family: pref.Family, Size: float32(t.points) * 96 / 72 / a.c.Zoom(), LineHeight: float32(pref.LineHeight) / 100}
}

func (a *app) appearance(t *tab) {
	pref := a.data.Settings
	t.term.SetFont(a.fontFor(t))
	palette := t.p.Terminal.Palette
	if palette == "" || palette == "auto" {
		palette = pref.Terminal.Palette
	}
	switch palette {
	case "light":
		t.term.SetTheme(terminal.LightTheme(), terminal.LightTheme())
	case "dark":
		t.term.SetTheme(terminal.DarkTheme(), terminal.DarkTheme())
	default:
		t.term.SetTheme(nil, nil)
	}
	mode := terminal.CopyOnSelectNone
	if pref.CopySelection {
		mode = terminal.CopyOnSelectClipboard
	}
	t.term.SetCopyOnSelect(mode)
	click := terminal.RightClickContextMenu
	if pref.RightPaste {
		click = terminal.RightClickPaste
	}
	t.term.SetRightClick(click)
}
