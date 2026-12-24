package main

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// Zero is a sentinel in these fields only. Ports and zoom stay required.
func optionalNumber(n int) *ui.Signal[string] {
	if n == 0 {
		return ui.NewSignal("")
	}
	return number(n)
}

func optionalValue(v *ui.Signal[string], limit int) int {
	if strings.TrimSpace(v.Peek()) == "" {
		return 0
	}
	return parseNumber(v, limit)
}

func unitField(label string, v *ui.Signal[string], placeholder, unit string, detail func() string) {
	formRow(label, func() {
		input := ui.TextInput(v).Placeholder(placeholder)
		input.Label(label).Style(formControl(), s.Width(212), s.MinWidth(70), s.Shrink(1))
		ui.Text(unit).Style(s.TextColor(formHint), s.NoShrink(true))
		if detail != nil {
			ui.Text(detail).Style(s.FontSize(12), s.TextColor(formHint), s.Shrink(1))
		}
	})
}

func (a *app) timers(timeout, keepalive *ui.Signal[string], global bool) {
	for i, item := range []struct {
		label     string
		value     *ui.Signal[string]
		inherited int
	}{
		{a.tr("连接超时", "Timeout"), timeout, a.data.Settings.Timeout},
		{a.tr("保活间隔", "Keepalive"), keepalive, a.data.Settings.Keepalive},
	} {
		placeholder := a.tr("继承全局", "Inherit global")
		if global {
			placeholder = a.tr("默认", "Default")
			if i == 1 {
				placeholder = a.tr("禁用", "Disabled")
			}
		}
		unitField(item.label, item.value, placeholder, a.tr("秒", "s"), func() string {
			raw := strings.TrimSpace(item.value.Get())
			if raw != "" && raw != "0" {
				return ""
			}
			n := item.inherited
			if global {
				n = 0
			}
			if n == 0 {
				if i == 1 {
					return a.tr("保活已禁用", "Keepalive disabled")
				}
				n = 15
			}
			return a.tr("实际生效 ", "Effective ") + strconv.Itoa(n) + a.tr(" 秒", " s")
		})
	}
}

type termForm struct{ family, palette, points, height *ui.Signal[string] }

func parseHistoryMiB(raw string) (int, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 16)
	return int(n), err == nil && n >= 1 && n <= 500
}

func (a *app) historyField(value *ui.Signal[string]) {
	label := a.tr("滚动历史", "Scrollback")
	formRow(label, func() {
		presets := []string{"1", "5", "10", "20", "50", "100", "200", "500"}
		input := ui.Autocomplete(value, presets, ui.AutocompleteOptions{OpenOnClick: true})
		input.Label(label+" (MiB)").Style(formControl(), s.Width(120), s.MinWidth(70), s.Shrink(1))
		ui.Text("MiB").Style(s.TextColor(formHint), s.NoShrink(true))
		ui.Text(a.tr("每个终端，范围 1–500", "1–500 per terminal")).Style(s.TextColor(formHint))
	})
	ui.Text(func() string {
		hint := a.tr("新建或重连时生效。", "Applies when opening or reconnecting a terminal.")
		if n, ok := parseHistoryMiB(value.Get()); ok && n > 100 {
			hint += a.tr(" 多个终端可能占用大量内存。", " Multiple terminals may use substantial memory.")
		}
		return hint
	}).Style(s.TextColor(formHint))
}

func terminalForm(v profile.Terminal) termForm {
	return termForm{ui.NewSignal(v.Family), ui.NewSignal(v.Palette), optionalNumber(v.Points), optionalNumber(v.LineHeight)}
}

func (f termForm) read() (profile.Terminal, bool) {
	v := profile.Terminal{Family: strings.TrimSpace(f.family.Peek()), Palette: f.palette.Peek(), Points: optionalValue(f.points, 32), LineHeight: optionalValue(f.height, 200)}
	return v, (v.Points == 0 || v.Points >= 8) && (v.LineHeight == 0 || v.LineHeight >= 80)
}

func (a *app) terminalEditor(f termForm, globalSize *ui.Signal[string]) {
	local := globalSize == nil
	placeholder := a.tr("系统默认", "System default")
	if local {
		placeholder = a.tr("继承全局", "Inherit global")
	}
	formField(a.tr("字体", "Font"), f.family).Placeholder(placeholder)
	if local {
		unitField(a.tr("字号", "Font size"), f.points, placeholder, "pt", func() string { return "8–32" })
	}
	unitField(a.tr("行高", "Line height"), f.height, placeholder, "%", func() string { return "80–200" })
	formRow(a.tr("终端配色", "Palette"), func() {
		auto := "auto"
		if f.palette.Peek() == "" {
			auto = ""
		}
		ui.SelectNamed(f.palette, []string{auto, "light", "dark"}, func(v string) string {
			switch v {
			case "light":
				return a.tr("浅色", "Light")
			case "dark":
				return a.tr("深色", "Dark")
			}
			if local {
				return a.tr("继承全局", "Inherit global")
			}
			return a.tr("跟随系统", "Follow system")
		}).Style(formControl(), s.Width(s.Fill))
	})
	// Two text lines only. Never attach a stream or alter a running terminal.
	formRow(a.tr("预览", "Preview"), func() {
		ui.Dynamic(func() {
			pref := a.data.Settings
			family := strings.TrimSpace(f.family.Get())
			points, _ := strconv.Atoi(f.points.Get())
			height, _ := strconv.Atoi(f.height.Get())
			mode := f.palette.Get()
			if local {
				if family == "" {
					family = pref.Terminal.Family
				}
				if points == 0 {
					points = pref.Points
				}
				if height == 0 {
					height = pref.Terminal.LineHeight
				}
				if mode == "" || mode == "auto" {
					mode = pref.Terminal.Palette
				}
			} else {
				points, _ = strconv.Atoi(globalSize.Get())
			}
			if family == "" {
				family = "monospace"
			}
			if points < 8 || points > 32 {
				points = 12
			}
			if height < 80 || height > 200 {
				height = 100
			}
			theme := terminal.LightTheme()
			if mode == "dark" || (mode != "light" && a.c.Theme().Dark) {
				theme = terminal.DarkTheme()
			}
			ui.Column().Style(s.Width(s.Fill), s.Radius(5), s.Padding(14), s.Background(theme.Background), s.TextColor(theme.Foreground), s.Font(family), s.FontSize(float32(points)*96/72/a.c.Zoom()), s.LineHeight(float32(height)*1.2/100), s.Overflow(s.Scroll)).Children(func() {
				ui.Text("$ echo Hoptern").Style(s.NoWrap(true), s.TextColor(theme.Palette[4]))
				ui.Text("Hoptern").Style(s.NoWrap(true))
			})
		})
	})
}
