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
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(4), s.Height(34), s.Background(bar)).OnKey(func(e ui.KeyEvent) bool {
			if e.Key == ui.KeyEscape {
				closeFind()
				return true
			}
			return false
		}).Children(func() {
			ui.TextInput(text).Placeholder(a.tr("终端查找", "Find in terminal")).Style(s.Width(220), s.MinWidth(40)).Label(a.tr("终端查找", "Find in terminal")).OnKey(func(e ui.KeyEvent) bool {
				switch e.Key {
				case ui.KeyEnter:
					if e.Mods&ui.Shift != 0 {
						move(-1)
					} else {
						move(1)
					}
					return true
				}
				return false
			}).Focus()
			ui.Text(t.matches)
			ui.Switch(exact, "Aa")
			ui.Button("↑").OnClick(func() { move(-1) })
			ui.Button("↓").OnClick(func() { move(1) })
			tool("x", a.tr("关闭", "Close"), 16, closeFind)
		})
	})
}
