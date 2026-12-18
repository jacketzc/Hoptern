package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *app) moreTabs(m *ui.Menu, t *tab) {
	if t.term != nil {
		m.Item(a.tr("查找", "Find") + "    " + a.keyText("find")).OnClick(func() {
			a.current.Set(t)
			a.post(func() {
				if a.current.Peek() == t {
					t.find.Set(true)
				}
			})
		})
	}
	m.Item(a.tr("重命名", "Rename tab")).OnClick(func() {
		name := ui.NewSignal(t.name())
		a.show(&dialog{build: func() {
			field(a.tr("标签名", "Tab name"), name).Focus()
			a.actions(func() {
				ui.PrimaryButton(a.tr("应用", "Apply")).OnClick(func() { a.finish(); t.custom = strings.TrimSpace(name.Peek()); bump(a.revision) })
			})
		}})
	})
	i := slices.Index(a.tabs, t)
	if i < 0 {
		return
	}
	m.Item(a.tr("关闭其他", "Close others")).Disabled(len(a.tabs) < 2).OnClick(func() { a.closeMany(t, false) })
	m.Item(a.tr("关闭右侧", "Close to right")).Disabled(i == len(a.tabs)-1).OnClick(func() { a.closeMany(t, true) })
	m.Separator()
}

func (a *app) closeSet(t *tab, right bool) []*tab {
	i := slices.Index(a.tabs, t)
	if i < 0 {
		return nil
	}
	if right {
		return slices.Clone(a.tabs[i+1:])
	}
	return slices.Delete(slices.Clone(a.tabs), i, i+1)
}

func (a *app) closeMany(t *tab, right bool) {
	list := a.closeSet(t, right)
	if len(list) == 0 {
		return
	}
	msg := fmt.Sprintf(a.tr("关闭 %d 个标签并结束对应 Shell？", "Close %d tabs and stop their shells?"), len(list))
	for _, v := range list {
		msg += "\n" + v.description()
	}
	a.ask(msg, a.tr("关闭", "Close"), func() {
		if !slices.Equal(list, a.closeSet(t, right)) {
			a.closeMany(t, right)
			return
		}
		for _, v := range list {
			a.closeTab(v)
		}
	}, nil)
}

// MyGo's native find folds ASCII. For exact case, inspect rendered rows in
// viewport-sized pages. Keep the selected location, never terminal contents.
func exactRows(term *terminal.Terminal, q string) []int {
	var matches []int
	v := term.Viewport()
	if q == "" || v.Rows == 0 {
		return nil
	}
	for base := 0; base < v.Total; base += v.Rows {
		term.ScrollToRow(base)
		top := term.Viewport().Top
		for i := max(0, base-top); i < v.Rows && top+i < v.Total; i++ {
			for range strings.Count(term.RowText(i), q) {
				matches = append(matches, top+i)
			}
		}
	}
	term.ScrollToRow(v.Top)
	return matches
}

func (a *app) findBar(t *tab) {
	ui.Show(t.find, func() {
		text, exact := ui.NewSignal(""), ui.NewSignal(false)
		index := 0
		var rows []int
		move := func(step int) {
			if !exact.Peek() {
				if step > 0 {
					t.term.SearchNext()
				} else {
					t.term.SearchPrevious()
				}
				return
			}
			if len(rows) > 0 {
				index = (index + step + len(rows)) % len(rows)
				t.term.ScrollToRow(max(0, rows[len(rows)-1-index]-t.term.Viewport().Rows/2))
			}
			t.matches.Set(fmt.Sprintf("%d / %d", min(index+1, len(rows)), len(rows)))
		}
		ui.Effect(func() {
			q := text.Get()
			t.exactFind = exact.Get()
			if t.exactFind {
				t.term.EndSearch()
				rows = exactRows(t.term, q)
				index = 0
				move(0)
			} else {
				t.matches.Set("")
				t.term.Search(q)
			}
		})
		closeFind := func() { t.find.Set(false); t.view.Focus() }
		ui.OnCleanup(func() { t.exactFind = false; t.term.EndSearch(); t.find.Set(false) })
		// Keep the existing 34 DIP slot above the terminal so the toolbar
		// cannot obscure a match on the first visible line.
		ui.Row().Style(s.Width(s.Fill), s.Height(34), s.NoShrink(true), s.Justify(s.End)).Children(func() {
			toolbar := ui.Row().Role(ui.RoleToolbar).Style(
				s.Width(398), s.MaxWidth(s.Percent(100)), s.Height(34), s.Align(s.Center), s.PaddingX(4), s.Gap(2),
				s.Background(side), s.BorderWidth(1), s.BorderColor(border), s.Radius(5), s.FocusWithin(s.BorderColor(accent)),
			).OnKey(func(e ui.KeyEvent) bool {
				if e.Key == ui.KeyEscape {
					closeFind()
					return true
				}
				return false
			})
			size := toolbar.Size()
			toolbar.Children(func() {
				ui.Show(func() bool { return size.Get().Width >= 300 }, func() {
					icon("search", 16).Style(s.TextColor(muted), s.MarginX(3))
				})
				label := a.tr("终端查找", "Find in terminal")
				ui.TextInputBase(text).Placeholder(label).Label(label).Style(
					s.Width(0), s.MinWidth(0), s.Grow(1), s.Height(26), s.PaddingX(2),
				).OnKey(func(e ui.KeyEvent) bool {
					if e.Key != ui.KeyEnter {
						return false
					}
					if e.Mods&ui.Shift != 0 {
						move(-1)
					} else {
						move(1)
					}
					return true
				}).Focus()
				ui.Text(t.matches).Style(
					s.Width(80), s.MaxWidth(s.Percent(21)), s.NoShrink(true), s.SingleLine(true),
					s.TextAlign(s.Center), s.FontSize(12), s.TextColor(muted),
				).TooltipTruncated()
				matchCase := a.tr("区分大小写", "Match case")
				ui.ToggleBase(exact).Label(matchCase).Tooltip(matchCase).Style(
					findButtonStyle(), s.Checked(s.Background(selected), s.TextColor(accent)),
				).Children(func() { ui.Text("Aa") })
				ui.Box().Style(s.Width(1), s.Height(16), s.Background(border), s.NoShrink(true))
				findIconButton("arrow-right", -90, a.tr("上一个", "Previous match"), "Shift+Enter", func() { move(-1) })
				findIconButton("arrow-right", 90, a.tr("下一个", "Next match"), "Enter", func() { move(1) })
				findIconButton("x", 0, a.tr("关闭", "Close"), "Esc", closeFind)
			})
		})
	})
}

func findButtonStyle() s.Attr {
	return s.Of(s.Width(26), s.Height(26), s.Radius(4), s.TextColor(muted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(selected), s.TextColor(fg)), s.FocusVisible(s.BorderWidth(1), s.BorderColor(accent)))
}

func findIconButton(name string, rotation int, label, key string, click func()) {
	ui.ButtonBase().Label(label).Tooltip(label + " (" + key + ")").Style(findButtonStyle()).OnClick(click).Children(func() {
		icon(name, 16).Style(s.Rotate(rotation))
	})
}
