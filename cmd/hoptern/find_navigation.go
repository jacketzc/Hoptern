package main

import (
	"fmt"
	"hash/maphash"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Identify an occurrence by its unwrapped line and offset. The process-local
// hash lets us relocate it without keeping a copy of terminal content.
var findLineSeed = maphash.MakeSeed()

type findHit struct {
	row, col int32
	key      uint64
}

func exactRows(term *terminal.Terminal, q string) []findHit {
	return findRows(term, term.Text(), q, false, nil)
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
func findRows(term *terminal.Terminal, text, q string, fold bool, matches []findHit) []findHit {
	v := term.Viewport()
	if q == "" || v.Cols == 0 || v.Rows == 0 {
		return nil
	}
	if fold {
		text, q = foldFindASCII(text), foldFindASCII(q)
	}
	matches = matches[:0]
	row, top := 0, v.Top
	for line := range strings.SplitSeq(text, "\n") {
		off, next := 0, strings.Index(line, q)
		var key uint64
		if next >= 0 {
			key = maphash.String(findLineSeed, line)
		}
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
				matches = append(matches, findHit{int32(row), int32(col), key + uint64(next)})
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

// Ghostty can drop its selection on reflow. Its public API only steps,
// scrolling at every step. Keep native highlights but seek directly for
// deep results. The toolbar counts from newest, hits from oldest.
type findNavigation struct {
	term         *terminal.Terminal
	output       *loggedStream
	query        string
	exact        bool
	cols, height int
	selected     int
	hits         []findHit
	nativeTotal  int
	seen         findOutput
	digest       uint64
	textBytes    int
	manual       bool
	dirty        bool
}

type findOutput struct {
	terminal.Viewport
	cursor int
	cycle  uint64
}

func (n *findNavigation) observe() findOutput {
	var state findOutput
	if n.output != nil {
		state.cycle = n.output.readCycle.Load()
	}
	state.Viewport = n.term.Viewport()
	state.cursor, _ = n.term.CursorRow()
	return state
}

func (n *findNavigation) resized() bool {
	x, y := n.term.Size()
	return x != n.cols || y != n.height
}

// Appending changes the newest-first number. Eviction changes the row
// even if the same number of matches remains. A scrolled-back viewport
// follows surviving output, so its shift also disambiguates repeated lines.
func (n *findNavigation) anchor(v terminal.Viewport, appended bool) (int, uint64) {
	old := len(n.hits) - n.selected
	pos := old
	// A manual viewport still follows retained rows on later eviction.
	// Only suppress recentering in seek, never the identity adjustment.
	if !appended && v.Cols == n.seen.Cols && v.Rows == n.seen.Rows && v.Top < n.seen.Top {
		dropped := n.seen.Top - v.Top
		pos -= sort.Search(len(n.hits), func(i int) bool { return int(n.hits[i].row) >= dropped })
	}
	return pos, n.hits[old].key
}

// A resize can discard part of history too, without a comparable physical
// row shift. Look for the closest surviving occurrence, falling back to the
// nearest remaining position if the selected line itself is gone.
func findRetainedIndex(hits []findHit, pos int, want uint64) int {
	pos = max(0, min(pos, len(hits)-1))
	for d := 0; d < len(hits); d++ {
		if i := pos - d; i >= 0 && hits[i].key == want {
			return i
		}
		if i := pos + d; d != 0 && i < len(hits) && hits[i].key == want {
			return i
		}
	}
	return pos
}

// At the top of history the viewport delta is only a lower bound on
// eviction. Align the longest surviving suffix with the new prefix, using
// both occurrence keys and row gaps to separate runs of identical lines.
// KMP keeps this linear even for dense, repetitive output.
func retainedHits(old, current []findHit) int {
	if len(current) == 0 {
		return 0
	}
	matches := func(h []findHit, i, j int) bool {
		return h[i].key == current[j].key && (j == 0 || h[i].row-h[i-1].row == current[j].row-current[j-1].row)
	}
	prefix := make([]int, len(current))
	advance := func(h []findHit, i, j int) int {
		for j > 0 && (j == len(current) || !matches(h, i, j)) {
			j = prefix[j-1]
		}
		if matches(h, i, j) {
			j++
		}
		return j
	}
	for i := 1; i < len(current); i++ {
		prefix[i] = advance(current, i, prefix[i-1])
	}
	count := 0
	for i := range old {
		count = advance(old, i, count)
	}
	return count
}

func (n *findNavigation) refresh() bool {
	state := n.observe()
	if !n.dirty && state == n.seen {
		return false
	}
	n.dirty = false
	text := n.term.Text()
	digest := maphash.String(findLineSeed, text)
	// Compare the previous contents against the prefix of the new buffer.
	// Scrolling and new output can arrive within the same refresh interval.
	// A retained prefix means a change in Top alone cannot prove eviction.
	sameGrid := state.Cols == n.cols && state.Rows == n.height
	appended := sameGrid && state.Total >= n.seen.Total && len(text) > n.textBytes &&
		maphash.String(findLineSeed, text[:n.textBytes]) == n.digest
	if !sameGrid {
		n.manual = false
	} else if state.Top != n.seen.Top && (appended || digest == n.digest && state.cycle == n.seen.cycle) {
		n.manual = !(state.AtBottom && n.seen.AtBottom)
	}
	// A change in Top alone can be either eviction or a user scrolling.
	// Leave a manually moved viewport alone when its history is unchanged.
	if state.Cols == n.cols && state.Rows == n.height && digest == n.digest &&
		(state.Top == n.seen.Top || state.cycle == n.seen.cycle) {
		n.seen = state
		return false
	}
	// Capture the old position before reusing the allocation for a busy
	// terminal. No need to copy the whole result set on every update.
	var pos int
	var key uint64
	retain := len(n.hits) > 0
	if retain {
		pos, key = n.anchor(state.Viewport, appended)
	}
	var prior []findHit
	if retain && sameGrid && !appended && state.Top == 0 && !state.AtBottom {
		// The old and new positions must coexist for alignment.
		prior, n.hits = n.hits, nil
	}
	n.hits = findRows(n.term, text, n.query, !n.exact, n.hits)
	if len(prior) > 0 {
		// A progress line can change in place while the user scrolls to
		// the top. Compare stationary and shifted matches before treating
		// a coincidental suffix (e.g. equal first and last lines) as eviction.
		kept := retainedHits(prior, n.hits)
		fixed := 0
		for fixed < len(prior) && fixed < len(n.hits) && prior[fixed] == n.hits[fixed] {
			fixed++
		}
		// Trust stationary matches only if the grid did not shrink and the
		// whole matching history above the editable screen still agrees.
		stable := fixed > 0 && state.Total >= n.seen.Total &&
			(fixed == len(prior) || int(prior[fixed].row) >= n.seen.Total-n.height)
		if stable && fixed >= kept {
			pos = len(prior) - n.selected
			if state.Top != n.seen.Top {
				n.manual = true
			}
		} else if kept > 0 {
			pos = kept - n.selected
		}
	}
	if retain {
		n.selected = len(n.hits) - findRetainedIndex(n.hits, pos, key)
	} else if n.nativeTotal > 0 {
		// Output may arrive between native search and the first direct seek.
		n.selected += max(0, len(n.hits)-n.nativeTotal)
		n.nativeTotal = 0
	}
	n.seen, n.digest, n.textBytes = state, digest, len(text)
	n.cols, n.height = state.Cols, state.Rows
	return true
}

func (n *findNavigation) seek(step int) string {
	updated := n.refresh()
	total := len(n.hits)
	n.selected = min(max(1, n.selected), total)
	if step != 0 {
		n.manual = false
	}
	if total > 0 && (updated && !n.manual || step != 0) {
		n.selected = 1 + (n.selected-1+step+total)%total
		top := max(0, min(int(n.hits[total-n.selected].row)-n.height/2, n.seen.Total-n.height))
		if top != n.seen.Top {
			n.term.ScrollToRow(top)
			v := n.term.Viewport()
			n.seen.Top, n.seen.AtBottom = v.Top, v.AtBottom
		}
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
	status := n.term.SearchStatus()
	n.selected = status.Selected
	if !status.Searching {
		n.nativeTotal = status.Total
	}
	n.cols, n.height = n.term.Size()
	return true
}

func bindFindNavigation(t *tab, f *paneFind) (func(int), func() string) {
	n := &f.navigation
	text, exact := f.text, f.exact
	// OnSearch can continue to report progress without a native selection.
	// In that case the toolbar shows the directly positioned result.
	direct := f.direct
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
		if n.term == t.term && n.query == q.text && n.exact == q.exact {
			return
		}
		*n = findNavigation{term: t.term, output: t.output, query: q.text, exact: q.exact}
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
			n.dirty = true
		}
	})
	// OnSearch does not fire for exact mode or equal-count evictions.
	// Coalesce live output and use the same check synchronously on a key.
	c := ui.Current()
	ui.Watch(func() bool { return text.Get() != "" && (exact.Get() || direct.Get() != "") }, func(active, _ bool) {
		if !active {
			return
		}
		var cancel func()
		var refresh func()
		refresh = func() {
			if n.dirty || n.observe() != n.seen {
				move(0)
			}
			cancel = c.After(100*time.Millisecond, refresh)
		}
		cancel = c.After(100*time.Millisecond, refresh)
		ui.OnCleanup(func() { cancel() })
	})
	return move, func() string {
		if count := direct.Get(); count != "" {
			return count
		}
		return t.matches.Get()
	}
}
