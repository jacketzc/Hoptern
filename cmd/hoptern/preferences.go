package main

import (
	"encoding/json"
	"errors"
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

var commands = []command{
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
}

func binding(keys map[string]string, cmd command) ui.KeyShortcut {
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
	for _, cmd := range commands {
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
			ui.Shortcut(k.Mods, k.Key, func() { a.shortcut(k.Mods, k.Key) })
		}
		ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyEqual, func() { a.shortcut(ui.Ctrl|ui.Shift, ui.KeyEqual) })
	})
}

func (a *app) shortcut(mods ui.Modifiers, key ui.Key) bool {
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
	if t != nil && t.find != nil && t.find.Peek() {
		return false
	}
	if key == ui.KeyK && mods == ui.Ctrl && a.data.Settings.TerminalCtrlK && t != nil && t.term != nil && t.view.FocusWithin() {
		return false
	}
	if key == ui.KeyEqual && mods == ui.Ctrl|ui.Shift {
		a.zoom(1)
		return true
	}
	for _, cmd := range commands {
		k := binding(a.data.Settings.Keys, cmd)
		if k.Key != key || k.Mods != mods {
			continue
		}
		switch cmd.id {
		case "new":
			a.editor(profile.Profile{})
		case "quick":
			a.quickDialog()
		case "local":
			a.localTerminal()
		case "duplicate":
			if t != nil {
				a.reopen(t, false)
			}
		case "close":
			if t != nil {
				a.closeTab(t)
			}
		case "find":
			if t != nil && t.term != nil {
				t.find.Set(true)
			}
		case "tree":
			a.find()
		case "next":
			if len(a.tabs) > 0 {
				a.current.Set(a.tabs[(slices.Index(a.tabs, t)+1)%len(a.tabs)])
			}
		case "in":
			a.zoom(1)
		case "out":
			a.zoom(-1)
		case "reset":
			a.zoom(0)
		}
		return true
	}
	return false
}

func (a *app) settings() {
	pref := a.data.Settings
	lang := ui.NewSignal(map[bool]string{true: "中文", false: "English"}[pref.Language == "zh"])
	themes := a.themeLabels()
	theme := ui.NewSignal(themes[a.themeIndex()])
	zoom, points := number(pref.Zoom), number(pref.Points)
	args := ui.NewSignal("")
	if len(pref.LocalArgs) > 0 {
		b, _ := json.Marshal(pref.LocalArgs)
		args.Set(string(b))
	}
	shell, dir := ui.NewSignal(pref.LocalShell), ui.NewSignal(pref.LocalDir)
	copySel, right, ctrlK := ui.NewSignal(pref.CopySelection), ui.NewSignal(pref.RightPaste), ui.NewSignal(pref.TerminalCtrlK)
	timeout, keepalive := optionalNumber(pref.Timeout), optionalNumber(pref.Keepalive)
	term := terminalForm(pref.Terminal)
	alg := algorithms(pref.Algorithms, false)
	keys := map[string]*ui.Signal[ui.KeyShortcut]{}
	for _, cmd := range commands {
		keys[cmd.id] = ui.NewSignal(binding(pref.Keys, cmd))
	}
	page, problem := ui.NewSignal(0), ui.NewSignal("")
	a.show(&dialog{form: true, build: func() {
		a.formHeader(a.tr("偏好设置", "Preferences"), "settings", page, a.tr("常规", "General"), a.tr("终端", "Terminal"), "SSH", a.tr("快捷键", "Shortcuts"))
		formPages(page, func(n int) {
			switch n {
			case 0:
				for _, item := range []struct {
					label   string
					v       *ui.Signal[string]
					options []string
				}{
					{a.tr("语言", "Language"), lang, []string{"中文", "English"}}, {a.tr("界面主题", "Theme"), theme, themes},
					{a.tr("界面缩放 %", "UI zoom %"), zoom, []string{"75", "90", "100", "110", "125", "150", "175", "200"}},
				} {
					formRow(item.label, func() { ui.Select(item.v, item.options).Style(formControl(), s.Width(s.Fill)) })
				}
			case 1:
				formField(a.tr("本地 Shell", "Local shell"), shell).Placeholder(a.tr("默认或绝对路径", "Default or absolute path"))
				formField(a.tr("参数 (JSON)", "Args (JSON)"), args).Placeholder(`["--login", "-i"]`)
				formField(a.tr("初始目录", "Start in"), dir).Placeholder(a.tr("主目录", "Home directory"))
				formRow(a.tr("字号", "Font size"), func() {
					ui.Select(points, fontSizes()).Style(formControl(), s.Width(212))
					ui.Text("pt").Style(s.TextColor(formHint))
				})
				a.terminalEditor(term, points)
				formRow("", func() { ui.Checkbox(copySel, a.tr("选中即复制", "Copy on selection")) })
				formRow("", func() { ui.Checkbox(right, a.tr("右键粘贴", "Right click to paste")) })
			case 2:
				a.timers(timeout, keepalive, true)
				formRuleLine()
				a.algorithmEditor(alg, true)
			case 3:
				formRow("", func() { ui.Checkbox(ctrlK, a.tr("终端优先接收 Ctrl+K", "Send Ctrl+K to focused terminal")) })
				ui.Button(a.tr("恢复默认", "Restore defaults")).OnClick(func() {
					for _, cmd := range commands {
						keys[cmd.id].Set(binding(nil, cmd))
					}
					ctrlK.Set(false)
				})
				for _, cmd := range commands {
					formRow(a.tr(cmd.zh, cmd.en), func() { ui.ShortcutRecorder(keys[cmd.id]).Style(s.Width(190)) })
				}
			}
		})
		formFooter(func() {
			ui.Text(problem).Tooltip(problem).Style(s.Grow(1), s.Width(54), s.SingleLine(true), s.TextColor(danger))
			a.cancelButton()
			primaryAction(a.tr("应用", "Apply")).OnClick(func() {
				pref.Keys = map[string]string{}
				for _, cmd := range commands {
					key := keys[cmd.id].Peek()
					if key.IsZero() {
						problem.Set(a.tr("快捷键不能为空", "Shortcut required"))
						return
					}
					pref.Keys[cmd.id] = key.Accelerator()
				}
				if validateKeys(pref.Keys) != nil {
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
				pref.CopySelection, pref.RightPaste, pref.TerminalCtrlK = copySel.Peek(), right.Peek(), ctrlK.Peek()
				pref.Language = map[bool]string{true: "zh", false: "en"}[lang.Peek() == "中文"]
				pref.Theme = themeModes[max(0, slices.Index(themes, theme.Peek()))]
				pref.Zoom, _ = strconv.Atoi(zoom.Peek())
				pref.Points, _ = strconv.Atoi(points.Peek())
				for _, t := range a.tabs {
					if pref.Points != a.data.Settings.Points && t.p.Terminal.Points == 0 {
						t.points = pref.Points
					}
				}
				a.finish()
				a.data.Settings = pref
				a.preferences()
				bump(a.revision)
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
