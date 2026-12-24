package main

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// A match retains only coordinates. A negative column means the grid
// contains variable-width text, so mark the row instead of guessing cells.
type findHit struct {
	row, col int32
}

func exactRows(term *terminal.Terminal, q string) []findHit {
	return findRows(term, q, false)
}

// Match Ghostty's ASCII-only folding without changing byte offsets.
func foldFindASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// Text joins soft wraps so matches can span them. RowText reads every
// cell separately, so consult the grid only for variable-width wraps.
func findRows(term *terminal.Terminal, q string, fold bool) []findHit {
	v := term.Viewport()
	if q == "" || v.Cols == 0 || v.Rows == 0 {
		return nil
	}
	text := term.Text()
	if fold {
		text, q = foldFindASCII(text), foldFindASCII(q)
	}
	var matches []findHit
	row, top := 0, v.Top
	for line := range strings.SplitSeq(text, "\n") {
		off, next := 0, strings.Index(line, q)
		ascii := len(line) == utf8.RuneCountInString(line)
		for {
			end := off + v.Cols
			if !ascii && end < len(line) {
				if row < top || row >= top+v.Rows {
					term.ScrollToRow(row)
					top = term.Viewport().Top
				}
				width := len(term.RowText(row - top))
				if width == 0 {
					// The terminal closed or its history was cleared.
					term.ScrollToRow(v.Top)
					return nil
				}
				end = off + width
			}
			for next >= 0 && next < end {
				col := -1
				if ascii {
					col = next - off
				}
				matches = append(matches, findHit{int32(row), int32(col)})
				base := next + len(q)
				next = strings.Index(line[base:], q)
				if next >= 0 {
					next += base
				}
			}
			row++
			if end >= len(line) {
				break
			}
			off = end
		}
	}
	if top != v.Top {
		term.ScrollToRow(v.Top)
	}
	return matches
}

// Keep the ordinal, newest first, independent of the grid. Ghostty can
// drop its selection on reflow. Its public API only steps, scrolling at
// every step. Keep native highlights but seek directly for deep results.
type findNavigation struct {
	term         *terminal.Terminal
	query        string
	exact        bool
	cols, height int
	selected     int
	hits         []findHit
}

func (n *findNavigation) resized() bool {
	x, y := n.term.Size()
	return x != n.cols || y != n.height
}

func (n *findNavigation) seek(step int) string {
	if n.hits == nil || n.resized() {
		n.cols, n.height = n.term.Size()
		if n.exact {
			n.hits = exactRows(n.term, n.query)
		} else {
			n.hits = findRows(n.term, n.query, true)
		}
	}
	total := len(n.hits)
	n.selected = min(max(1, n.selected), total)
	if total > 0 {
		n.selected = 1 + (n.selected-1+step+total)%total
		n.term.ScrollToRow(int(n.hits[total-n.selected].row) - n.height/2)
	}
	return fmt.Sprintf("%d / %d", n.selected, total)
}

// Direct positioning leaves the native highlights intact but Ghostty no
// longer distinguishes the current one. Outline it independently of the
// user's text selection. MyGo's default horizontal padding is 6 DIP.
func (n *findNavigation) drawCurrent(p *ui.Painter, box ui.Rect) {
	if n.selected == 0 || n.selected > len(n.hits) {
		return
	}
	hit := n.hits[len(n.hits)-n.selected]
	v := n.term.Viewport()
	h, top, ok := n.term.RowMetrics()
	y := int(hit.row) - v.Top
	if !ok || y < 0 || y >= v.Rows || v.Cols != n.cols {
		return
	}
	r := ui.Rect{X: box.X + 1, Y: box.Y + top + float32(y)*h, W: 3, H: h}
	if hit.col < 0 {
		p.Fill(r, accent, 1)
		return
	}
	scale := float64(p.Scale())
	pad := math.Round(6 * scale)
	cell := math.Floor((math.Round(float64(box.W)*scale) - 2*pad) / float64(v.Cols))
	r.X = box.X + float32((pad+float64(hit.col)*cell)/scale)
	r.W = float32(float64(min(len(n.query), v.Cols-int(hit.col))) * cell / scale)
	p.Border(r, accent, 2, 1)
}

// A key can arrive after the grid changed but before MyGo's next search
// refresh. In that window its reported selection is stale. Use the saved
// ordinal directly, just as for a result far from both ends of the search.
func (n *findNavigation) moveNative(step int) bool {
	now := n.term.SearchStatus()
	if n.selected > 0 && now.Text == n.query {
		if now.Selected == 0 {
			// Restore nearby native highlights within this update only.
			steps, advance := n.selected, n.term.SearchNext
			if reverse := now.Total + 1 - n.selected; reverse < steps {
				steps, advance = reverse, n.term.SearchPrevious
			}
			if now.Searching || steps < 1 || steps > 8 {
				return false
			}
			for range steps {
				advance()
			}
		} else if step != 0 && n.resized() {
			return false
		}
	}
	if step > 0 {
		n.term.SearchNext()
	} else if step < 0 {
		n.term.SearchPrevious()
	}
	n.selected = n.term.SearchStatus().Selected
	n.cols, n.height = n.term.Size()
	return true
}

func bindFindNavigation(t *tab, text *ui.Signal[string], exact *ui.Signal[bool]) (func(int), func() string) {
	n := findNavigation{term: t.term}
	// OnSearch can continue to report progress without a native selection.
	// In that case the toolbar shows the directly positioned result.
	direct := ui.NewSignal("")
	seek := func(step int) {
		direct.Set(n.seek(step))
		t.view.DrawOver(n.drawCurrent)
	}
	move := func(step int) {
		if n.exact {
			t.matches.Set(n.seek(step))
		} else if direct.Peek() != "" || !n.moveNative(step) {
			seek(step)
		}
	}
	type query struct {
		text  string
		exact bool
	}
	ui.Watch(func() query { return query{text.Get(), exact.Get()} }, func(q, _ query) {
		view := t.view
		ui.OnCleanup(func() {
			if direct.Peek() != "" && view.Valid() {
				view.DrawOver(nil)
			}
		})
		n = findNavigation{term: t.term, query: q.text, exact: q.exact}
		t.exactFind = q.exact
		direct.Set("")
		if q.exact {
			t.term.EndSearch()
			move(0)
		} else {
			t.matches.Set("")
			t.term.Search(q.text)
		}
	})
	ui.Watch(t.size.Get, func(_, _ string) {
		if !n.resized() {
			return
		}
		if n.exact || direct.Peek() != "" {
			move(0)
		} else if n.selected > 0 {
			// MyGo reports the previous selection before updating the grid.
			// Request a refresh even if no more terminal output arrives.
			n.term.Search(n.query)
		}
	})
	ui.Watch(t.matches.Get, func(_, _ string) {
		if n.exact {
			return
		}
		if direct.Peek() == "" {
			move(0)
		} else if now := n.term.SearchStatus(); !now.Searching && now.Total != len(n.hits) {
			n.hits = nil
			seek(0)
		}
	})
	return move, func() string {
		if count := direct.Get(); count != "" {
			return count
		}
		return t.matches.Get()
	}
}
