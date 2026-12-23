package main

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/remote"
)

var algorithmNames = []string{"KEX", "Cipher", "MAC", "Host Key", "Public Key Authentication"}

type algorithmForm struct {
	values    *ui.Signal[[5]string]
	legacy    *ui.Signal[bool]
	inherited [5]string
}

func algorithms(v [5]string, legacy bool) *algorithmForm {
	return &algorithmForm{ui.NewSignal(v), ui.NewSignal(legacy), [5]string{}}
}

func (f *algorithmForm) algoSet(i int, value string) {
	v := f.values.Peek()
	v[i] = value
	f.values.Set(v)
}

func (a *app) algorithmEditor(f *algorithmForm, global bool) {
	group := ui.NewSignal(algorithmNames[0])
	index := ui.NewMemo(func() int { return slices.Index(algorithmNames, group.Get()) })
	raw := ui.NewMemo(func() string { return f.values.Get()[index.Get()] })
	mode, reset := a.tr("继承全局", "Inherit global"), a.tr("恢复继承", "Restore inheritance")
	if global {
		mode, reset = a.tr("安全默认", "Secure defaults"), a.tr("恢复默认", "Restore defaults")
	}
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Wrap(true), s.Align(s.Center), s.Gap(10)).Children(func() {
		ui.SelectNamed(group, algorithmNames, a.algoGroupLabel).Label(a.tr("算法组", "Algorithm group")).
			Style(s.Width(242), s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Height(32), s.PaddingX(10), s.Radius(5),
				s.Background(bg), s.BorderColor(border), s.TextColor(fg)).TooltipTruncated()
		ui.Row().Style(s.Grow(1), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Text(func() string {
				if raw.Get() == "" {
					return mode
				}
				return a.tr("自定义", "Custom")
			}).Style(s.FontSize(12), s.TextColor(muted), s.Grow(1))
			ui.ButtonBase().Disabled(func() bool { return raw.Get() == "" }).OnClick(func() { f.algoSet(index.Peek(), "") }).
				Style(s.Height(28), s.PaddingX(6), s.Radius(4), s.TextColor(accent), s.Hover(s.Background(bar))).
				Children(func() { ui.Text(reset) })
		})
	})
	ui.DynamicOn(index.Get, func(i int) {
		a.algoTable(f, global, i)
	})
	if !global {
		ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Wrap(true), s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Checkbox(f.legacy, a.tr("允许本连接使用旧算法", "Allow legacy algorithms for this connection")).Style(s.MaxWidth(s.Percent(100)))
			ui.Text(a.tr("安全性较低", "Less secure")).Style(s.FontSize(12), s.TextColor(danger))
		})
	}
	ui.Show(func() bool { return raw.Get() == "-" }, func() {
		ui.Text(a.tr("请至少选择一种算法。", "Select at least one algorithm.")).Style(s.FontSize(12), s.TextColor(danger))
	}, func() {
		ui.Text(a.tr("按优先级从上到下协商。修改仅影响新连接。", "Negotiated in priority order. Changes apply only to new connections.")).Style(s.FontSize(12), s.TextColor(muted))
	})
}

func (a *app) algoGroupLabel(group string) string {
	switch group {
	case "KEX":
		return a.tr("密钥交换 (KEX)", "Key exchange (KEX)")
	case "Cipher":
		return a.tr("加密算法 (Cipher)", "Cipher")
	case "MAC":
		return a.tr("消息认证 (MAC)", "Message authentication (MAC)")
	case "Host Key":
		return a.tr("主机密钥 (Host Key)", "Host Key")
	default:
		return a.tr("用户签名 (Public Key Authentication)", "Public Key Authentication")
	}
}

// Match SSH's whitespace handling without changing the stored tokens. Even
// invalid duplicate entries need independent controls so they can be removed.
type algoRowKey struct {
	name       string
	occurrence int
}

func (key algoRowKey) algoPosition(list []string) int {
	for i, raw := range list {
		if strings.TrimSpace(raw) == key.name {
			key.occurrence--
			if key.occurrence == 0 {
				return i
			}
		}
	}
	return -1
}

func (a *app) algoTable(f *algorithmForm, global bool, i int) {
	enabled := ui.NewMemoFunc(func() []string {
		current := f.values.Get()[i]
		if current == "" {
			current = f.inherited[i]
		}
		switch current {
		case "":
			return remote.Options(false)[i]
		case "-":
			return nil
		default:
			return strings.Split(current, ",")
		}
	}, slices.Equal[[]string])
	rows := func() []algoRowKey {
		var list []algoRowKey
		seen := make(map[string]int)
		for _, raw := range enabled.Get() {
			name := strings.TrimSpace(raw)
			seen[name]++
			list = append(list, algoRowKey{name, seen[name]})
		}
		for _, name := range remote.Options(!global && f.legacy.Get())[i] {
			if seen[name] == 0 {
				list = append(list, algoRowKey{name, 1})
			}
		}
		return list
	}
	update := func(list []string) {
		value := strings.Join(list, ",")
		if value == "" {
			value = "-" // An empty list or a lone empty token must never inherit.
		}
		f.algoSet(i, value)
	}
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.BorderWidth(1), s.BorderColor(border),
		s.Radius(6), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(31), s.Align(s.Center), s.Background(bar),
			s.TextColor(muted), s.FontSize(12), s.PaddingRight(10)).Children(func() {
			ui.Text(a.tr("顺序", "Order")).Style(s.Width(52), s.TextAlign(s.Center), s.NoShrink(true))
			ui.Text(a.tr("启用与算法名称", "Enabled algorithms")).Style(s.SingleLine(true), s.Grow(1))
			ui.Text(a.tr("优先级", "Priority")).Style(s.Width(64), s.TextAlign(s.Center), s.NoShrink(true))
		})
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(8*31), s.Overflow(s.Scroll)).Children(func() {
			// Keep each control with its algorithm while the order changes.
			ui.For(rows, func(key algoRowKey) algoRowKey { return key }, func(key algoRowKey) {
				a.algoRow(key, enabled, update)
			})
		})
	})
}

func (a *app) algoRow(key algoRowKey, enabled ui.Reader[[]string], update func([]string)) {
	name := key.name
	if name == "" {
		name = a.tr("空算法名", "Empty algorithm name")
	}
	pos := ui.NewSignal(-1)
	checked := ui.NewSignal(false)
	// Removing the first of two adjacent duplicates can leave the same key
	// at the same index. Refresh the checkbox on every list change.
	ui.Effect(func() {
		i := key.algoPosition(enabled.Get())
		pos.Set(i)
		checked.Set(i >= 0)
	})
	row := ui.Row().Style(s.Width(s.Fill), s.Height(31), s.NoShrink(true), s.Align(s.Center), s.PaddingRight(10),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(border), s.Hover(s.Background(bar)))
	ctx := ui.Current()
	apply := func(v []string) {
		update(v)
		// Wait for the keyed list to move the row before revealing it.
		ctx.Post(func() { row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true}) })
	}
	row.Children(func() {
		ui.Text(func() string {
			if i := pos.Get(); i >= 0 {
				return strconv.Itoa(i + 1)
			}
			return ""
		}).Style(s.Width(52), s.NoShrink(true), s.TextAlign(s.Center), s.TextColor(muted))
		check := ui.Checkbox(checked, "").Label(name).TooltipTruncated().Style(s.Width(0), s.MinWidth(0), s.Grow(1), s.Gap(10), s.Height(28)).
			OnChange(func() {
				v := slices.Clone(enabled.Peek())
				if i := pos.Peek(); i >= 0 {
					v = slices.Delete(v, i, i+1)
				} else {
					v = append(v, key.name)
				}
				apply(v)
			})
		check.Children(func() {
			ui.Text(name).Style(s.Font("monospace"), s.FontSize(13), s.SingleLine(true), s.TextColor(func() s.Color {
				if checked.Get() {
					return fg
				}
				return muted
			}))
		})
		move := func(delta int, label string) {
			disabled := func() bool {
				i := pos.Get()
				return i < 0 || i+delta < 0 || i+delta >= len(enabled.Get())
			}
			ui.ButtonBase().Label(label+" "+name).Tooltip(label).Disabled(disabled).
				Style(s.Width(28), s.Height(24), s.MarginX(2), s.Radius(4), s.TextColor(muted), s.Hover(s.Background(selected), s.TextColor(fg))).
				OnClick(func() {
					v := slices.Clone(enabled.Peek())
					i := pos.Peek()
					v[i], v[i+delta] = v[i+delta], v[i]
					apply(v)
				}).Children(func() { icon("arrow-right", 16).Style(s.Rotate(delta * 90)) })
		}
		move(-1, a.tr("提高优先级", "Move up"))
		move(1, a.tr("降低优先级", "Move down"))
	})
}

// Copies start without legacy consent. Empty groups inherit the normal
// defaults, which are still validated with legacy disabled.
func secureAlgorithms(groups [5]string) [5]string {
	for i, allowed := range remote.Options(false) {
		var keep []string
		for _, raw := range strings.Split(groups[i], ",") {
			if name := strings.TrimSpace(raw); slices.Contains(allowed, name) {
				keep = append(keep, name)
			}
		}
		groups[i] = strings.Join(keep, ",")
	}
	return groups
}
