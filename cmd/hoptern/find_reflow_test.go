package main

import (
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func reflowSearchWindow(t *testing.T) (*app, *tab, *ui.Tester) {
	t.Helper()
	a, tab, w, _ := reflowSearchStream(t)
	return a, tab, w
}

func reflowSearchStream(t *testing.T) (*app, *tab, *ui.Tester, net.Conn) {
	t.Helper()
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	a, w := fixtureWindow(t)
	tab, ctx := a.newTab(profile.Profile{ID: "reflow"}, nil)
	conn, peer := net.Pipe()
	t.Cleanup(func() { peer.Close() })
	a.attach(ctx, tab, findTestStream{conn})
	if tab.term == nil {
		t.Fatal("terminal unavailable")
	}
	w.Frame()
	w.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	w.Frame()
	w.Frame()
	return a, tab, w, peer
}

func TestFindExactWrappedReflow(t *testing.T) {
	a, tab, w := reflowSearchWindow(t)
	term := tab.term
	cols, height := term.Size()
	// Each line wraps in Islands but fits in the wider pane. Keep the
	// three matches more than a viewport apart, including after reflow.
	pad := strings.Repeat(strings.Repeat("a", cols+1)+"\r\n", height+5)
	split := strings.Repeat("a", cols-3) + "Needle0\r\n"
	term.Feed([]byte(pad + split + pad + "Needle1\r\nneedle\r\n" + pad + "Needle2\r\n" + pad))
	w.Frame()
	w.Type("Needle")
	w.Frame()
	jumpClick(t, w, "Aa")
	check := func(want int) {
		t.Helper()
		for range 4 {
			w.Frame()
		}
		if !tab.exactFind || tab.matches.Peek() != fmt.Sprintf("%d / 3", 3-want) {
			t.Fatal("exact search ordinal changed")
		}
		prev := ""
		for i := range term.Viewport().Rows {
			line := term.RowText(i)
			if strings.Contains(prev+line, fmt.Sprintf("Needle%d", want)) {
				return
			}
			prev = line
		}
		t.Fatalf("exact match %d out of view after reflow", want)
	}
	jumpClick(t, w, "Next match")
	check(1)
	chooseWorkspaceLayout(t, a, w, "Classic", "Apply")
	check(1)
	jumpClick(t, w, "Next match")
	check(0)
	a.sidebarWidth.Set(450)
	check(0)
	jumpClick(t, w, "Previous match")
	check(1)
	jumpClick(t, w, "Connections")
	check(1)
	jumpClick(t, w, "Previous match")
	check(2)
	chooseWorkspaceLayout(t, a, w, "Islands", "Apply")
	check(2)
	jumpClick(t, w, "Connections")
	check(2)
	jumpClick(t, w, "Next match")
	check(1)
}

func TestFindNativeLongReflow(t *testing.T) {
	a, tab, w := reflowSearchWindow(t)
	term := tab.term
	const total, selected = 4000, 2000
	var history strings.Builder
	for i := total; i > 0; i-- {
		fmt.Fprintf(&history, "%c %04d\r\n", "xX"[i%2], i)
	}
	term.Feed([]byte(history.String()))
	w.Frame()
	w.Type("x")
	mappingWait(t, w, func() bool {
		w.Advance(10 * time.Millisecond)
		return !term.SearchStatus().Searching && term.SearchStatus().Total == total
	})
	start := time.Now()
	for range selected - 1 {
		term.SearchNext()
	}
	w.Frame()
	t.Logf("fixture selection took %v", time.Since(start))
	if term.SearchStatus().Selected != selected {
		t.Fatal("could not select middle match")
	}
	top := term.Viewport().Top
	a.sidebar.Set(false)
	want := selected
	start = time.Now()
	for frame := range 20 {
		w.Advance(16 * time.Millisecond)
		w.Frame()
		if frame == 1 {
			w.Key(0, ui.KeyEnter)
			want++
		}
		if v := term.Viewport(); v.Top < top-v.Rows || v.Top > top+v.Rows {
			t.Fatalf("reflow scrolled through an unrelated page at frame %d", frame)
		}
		if frame > 1 && w.HasExactText(fmt.Sprintf("%d / %d", want, total)) &&
			strings.Contains(term.RowText(term.Viewport().Rows/2), fmt.Sprintf(" %04d", want)) {
			t.Logf("restored match and navigation in %d frames (%v)", frame+1, time.Since(start))
			w.Key(ui.Shift, ui.KeyEnter)
			w.Frame()
			status := term.SearchStatus()
			if status.Text != "x" || status.Total != total ||
				!w.HasExactText(fmt.Sprintf("%d / %d", selected, total)) ||
				!strings.Contains(term.RowText(term.Viewport().Rows/2), fmt.Sprintf(" %04d", selected)) {
				t.Fatal("previous match after restore")
			}
			chooseWorkspaceLayout(t, a, w, "Classic", "Apply")
			jumpClick(t, w, "Connections")
			jumpClick(t, w, "Next match")
			if !w.HasExactText(fmt.Sprintf("%d / %d", want, total)) ||
				!strings.Contains(term.RowText(term.Viewport().Rows/2), fmt.Sprintf(" %04d", want)) {
				t.Fatal("navigation after second reflow")
			}
			jumpClick(t, w, "Aa")
			if !tab.exactFind || !w.HasExactText(fmt.Sprintf("1 / %d", total/2)) {
				t.Fatal("mode switch retained stale count")
			}
			return
		}
	}
	t.Fatal("navigation during reflow lost the original ordinal or took too many frames")
}

func TestFindNativeIdleReflow(t *testing.T) {
	a, tab, w := reflowSearchWindow(t)
	term := tab.term
	cols, height := term.Size()
	pad := strings.Repeat(strings.Repeat("a", cols+1)+"\r\n", height+5)
	term.Feed([]byte(strings.Repeat("x\r\n", 40) + pad + "X middle\r\n" + pad + strings.Repeat("x\r\n", 40)))
	w.Frame()
	w.Type("x")
	mappingWait(t, w, func() bool { return term.SearchStatus().Total == 81 })
	for range 40 {
		term.SearchNext()
	}
	w.Frame()
	a.sidebar.Set(false)
	for range 8 {
		w.Advance(16 * time.Millisecond)
		w.Frame()
	}
	if !w.HasExactText("41 / 81") || !strings.Contains(term.RowText(term.Viewport().Rows/2), "middle") {
		t.Fatal("idle reflow lost the selected native match")
	}
	w.Type(" middle")
	mappingWait(t, w, func() bool { return w.HasExactText("1 / 1") })
	if term.SearchStatus().Selected != 1 {
		t.Fatal("new query did not reset native navigation")
	}
}

func TestFindLiveReflow(t *testing.T) {
	for _, mode := range []string{"native", "exact"} {
		for _, output := range []string{"append", "evict"} {
			t.Run(mode+"/"+output, func(t *testing.T) {
				a, tab, w := reflowSearchWindow(t)
				term := tab.term
				cols, _ := term.Size()
				var history strings.Builder
				if output == "evict" {
					history.WriteString(strings.Repeat("padding\r\n", 4000))
				}
				for i := range 41 {
					if output == "evict" && i == 1 {
						// Leave room to evict one match without losing its successors.
						history.WriteString(strings.Repeat("gap\r\n", 2000))
					}
					fmt.Fprintf(&history, "%s\r\nHit-%03d\r\n", strings.Repeat("a", cols+1), i)
				}
				term.Feed([]byte(history.String()))
				w.Frame()
				w.Type("Hit")
				mappingWait(t, w, func() bool {
					w.Advance(10 * time.Millisecond)
					return term.SearchStatus().Total == 41 && !term.SearchStatus().Searching
				})
				if mode == "exact" {
					jumpClick(t, w, "Aa")
				}
				for range 20 {
					jumpClick(t, w, "Next match")
				}
				a.sidebar.Set(false)
				first := 0
				check := func(id, total int) {
					t.Helper()
					for range 6 {
						w.Advance(50 * time.Millisecond)
						w.Frame()
					}
					if !w.HasExactText(fmt.Sprintf("%d / %d", total-id, total-first)) {
						t.Fatalf("wrong ordinal for occurrence %d of %d", id, total)
					}
					if !strings.Contains(term.RowText(term.Viewport().Rows/2), fmt.Sprintf("Hit-%03d", id)) {
						t.Fatalf("lost occurrence %d of %d", id, total)
					}
				}
				check(20, 41)
				total := 41
				if output == "append" {
					for range 3 {
						term.Feed(fmt.Appendf(nil, "Hit-%03d\r\n", total))
						total++
						check(20, total)
					}
				} else {
					// Drop only older padding, leaving exactly the same matches.
					before := term.Viewport()
					lines := 0
					for lines < 30000 && term.Viewport().Total == before.Total+lines {
						term.Feed([]byte(strings.Repeat("tail\r\n", 1024)))
						lines += 1024
					}
					dropped := before.Total + lines - term.Viewport().Total
					if dropped <= 0 || dropped >= before.Top {
						t.Fatalf("fixture needs eviction before the selected row, dropped %d", dropped)
					}
					t.Logf("evicted %d rows with unchanged match count", dropped)
					check(20, total)
				}
				jumpClick(t, w, "Next match")
				check(19, total)
				if output == "evict" {
					// Replace the oldest match in the same update. The count
					// stays constant while both the row and ordinal change.
					current := term.Text()
					oldest := strings.Index(current, "Hit-000")
					if oldest < 0 {
						t.Fatal("oldest match evicted too early")
					}
					lines := strings.Count(current[:oldest], "\n") + 500
					term.Feed([]byte(strings.Repeat("tail\r\n", lines)))
					term.Feed(fmt.Appendf(nil, "Hit-%03d\r\n", total))
					first++
					total++
					if current := term.Text(); strings.Contains(current, "Hit-000") || !strings.Contains(current, "Hit-001") {
						t.Fatal("fixture did not replace just the oldest match")
					}
					check(19, total)
				}
				// A new result and navigation may arrive in the same frame.
				term.Feed(fmt.Appendf(nil, "Hit-%03d\r\n", total))
				total++
				jumpClick(t, w, "Previous match")
				check(20, total)
				chooseWorkspaceLayout(t, a, w, "Classic", "Apply")
				jumpClick(t, w, "Connections")
				check(20, total)
				jumpClick(t, w, "Previous match")
				check(21, total)
			})
		}
	}
}

func TestFindLivePartialLine(t *testing.T) {
	a, tab, w, peer := reflowSearchStream(t)
	term := tab.term
	term.Feed([]byte("Match older\r\n" + strings.Repeat("padding\r\n", 100) +
		"Match selected\r\n" + strings.Repeat("tail\r\n", 100)))
	w.Frame()
	w.Type("Match")
	w.Frame()
	jumpClick(t, w, "Aa")
	a.sidebar.Set(false)
	for range 4 {
		w.Frame()
	}
	// Two reads complete a match without changing the cursor row or
	// the number of rows. The cursor is outside the current viewport.
	if err := peer.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"Ma", "tch new"} {
		if _, err := peer.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
		w.Advance(150 * time.Millisecond)
	}
	mappingWait(t, w, func() bool {
		w.Advance(100 * time.Millisecond)
		return w.HasExactText("2 / 3")
	})
	if !strings.Contains(term.RowText(term.Viewport().Rows/2), "selected") {
		t.Fatal("partial output moved the selected match")
	}
	jumpClick(t, w, "Previous match")
	if !term.Viewport().AtBottom {
		t.Fatal("new match omitted from navigation")
	}
}

func TestFindManualScroll(t *testing.T) {
	_, tab, w := reflowSearchWindow(t)
	term := tab.term
	term.Feed([]byte(strings.Repeat("hit\r\n", 120)))
	w.Frame()
	w.Type("hit")
	w.Frame()
	jumpClick(t, w, "Aa")
	term.ScrollToRow(10)
	w.Advance(300 * time.Millisecond)
	w.Frame()
	if term.Viewport().Top != 10 || !w.HasExactText("1 / 120") {
		t.Fatal("search refresh mistook manual scrolling for eviction")
	}
	jumpClick(t, w, "Next match")
	if !term.Viewport().AtBottom || !w.HasExactText("2 / 120") {
		t.Fatal("navigation changed after manual scrolling")
	}
}

func TestFindDenseWrappedHistory(t *testing.T) {
	_, tab, w := reflowSearchWindow(t)
	term := tab.term
	cols, _ := term.Size()
	history := strings.Repeat("界", cols) + "\r\n" +
		strings.Repeat(strings.Repeat("xX", 20)+"\r\n", 2500)
	term.Feed([]byte(history))
	w.Frame()
	// Seed the ordinal directly to keep this fixture independent of the
	// cost of 49,999 individual key presses in MyGo.
	n := findNavigation{term: term, query: "x", selected: 50000}
	for _, tc := range []struct {
		step, want, offset, col int
	}{{0, 50000, 0, 0}, {1, 50001, -1, 39}, {-1, 50000, 0, 0}, {-1, 49999, 0, 1}} {
		if n.seek(tc.step) != fmt.Sprintf("%d / 100000", tc.want) {
			t.Fatal("dense history match count")
		}
		v := term.Viewport()
		if v.Top+v.Rows/2 != 2+1250+tc.offset || int(n.hits[len(n.hits)-n.selected].col) != tc.col {
			t.Fatal("wrong location after wide characters or multiple hits on one row")
		}
	}
	// All 2,500 matching lines are identical. A new identical line moves
	// the ordinal by 40 without moving the selected row or column.
	top := term.Viewport().Top
	term.Feed([]byte(strings.Repeat("Xx", 20) + "\r\n"))
	if n.seek(0) != "50039 / 100040" || term.Viewport().Top != top || n.hits[len(n.hits)-n.selected].col != 1 {
		t.Fatal("repeated line changed the selected occurrence")
	}
	if n.seek(1) != "50040 / 100040" || n.seek(1) != "50041 / 100040" || term.Viewport().Top != top-1 {
		t.Fatal("navigation across repeated lines skipped the adjacent row")
	}
}

func TestFindManualScrollWithOutput(t *testing.T) {
	_, tab, w := reflowSearchWindow(t)
	term := tab.term
	term.Feed([]byte(strings.Repeat("hit\r\n", 120)))
	w.Frame()
	w.Type("hit")
	w.Frame()
	jumpClick(t, w, "Aa")
	term.ScrollToRow(10)
	for _, line := range []string{"other", "another"} {
		term.Feed([]byte(line + "\r\n"))
		w.Advance(300 * time.Millisecond)
		w.Frame()
		if term.Viewport().Top != 10 || !w.HasExactText("1 / 120") {
			t.Fatal("output overrode manual scroll or changed selection", term.Viewport().Top)
		}
	}
	term.Feed([]byte("hit\r\n"))
	w.Advance(300 * time.Millisecond)
	w.Frame()
	if term.Viewport().Top != 10 || !w.HasExactText("2 / 121") {
		t.Fatal("manual scroll lost on new match")
	}
	jumpClick(t, w, "Next match")
	if !term.Viewport().AtBottom || !w.HasExactText("3 / 121") {
		t.Fatal("navigation changed after live scroll")
	}
}

func TestFindEvictionAfterManualScroll(t *testing.T) {
	for _, top := range []int{4000, 0, 10} {
		t.Run(fmt.Sprint(top), func(t *testing.T) { checkScrolledEviction(t, top) })
	}
}

func checkScrolledEviction(t *testing.T, top int) {
	_, tab, _ := reflowSearchWindow(t)
	term := tab.term
	term.Feed([]byte(strings.Repeat("hit\r\n", 6000)))
	n := findNavigation{term: term, query: "hit", selected: 200}
	if n.seek(0) != "200 / 6000" {
		t.Fatal("fixture")
	}
	term.ScrollToRow(top)
	n.seek(0)
	before := term.Viewport()
	lines := 0
	for lines < 30000 && term.Viewport().Total == before.Total+lines {
		term.Feed([]byte(strings.Repeat("tail\r\n", 1024)))
		lines += 1024
	}
	term.Feed([]byte("hit\r\n"))
	after := term.Viewport()
	dropped := before.Total + lines + 1 - after.Total
	if dropped <= 0 || dropped >= 5799 || after.Top != max(0, before.Top-dropped) {
		t.Fatal("expected history eviction")
	}
	if got := n.seek(0); got != fmt.Sprintf("201 / %d", 6001-dropped) || term.Viewport().Top != after.Top {
		t.Fatal("lost identical match after manual scroll", got, dropped)
	}
	n.seek(1)
	v := term.Viewport()
	if v.Top+v.Rows/2 != 5799-dropped {
		t.Fatal("wrong next occurrence")
	}
}

func TestFindTopLastRowRewrite(t *testing.T) {
	for _, separate := range []bool{true, false} {
		t.Run(fmt.Sprint(separate), func(t *testing.T) {
			_, tab, _ := reflowSearchWindow(t)
			term := tab.term
			term.Feed([]byte("hit edge\r\n" + strings.Repeat("hit\r\n", 118) + "hit edge"))
			n := findNavigation{term: term, query: "hit", selected: 20}
			if n.seek(0) != "20 / 120" {
				t.Fatal("fixture")
			}
			before := term.Viewport()
			term.ScrollToRow(0)
			if separate {
				n.seek(0)
			}
			term.Feed([]byte("\rhit new!\r\n"))
			if got := n.seek(0); got != "20 / 120" || term.Viewport().Top != 0 || term.Viewport().Total != before.Total+1 {
				t.Fatal("changed match on a last-row rewrite", got, term.Viewport())
			}
			n.seek(1)
			if v := term.Viewport(); v.Top+v.Rows/2 != 99 {
				t.Fatal("wrong next occurrence", v)
			}
		})
	}
}

// Matching rows alone suggest a longer unchanged prefix than the retained
// suffix. The separator and the loss of an entire VT page prove eviction.
func TestFindTopPageEviction(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	term, err := terminal.New(terminal.Options{Conn: findTestStream{conn}, Scrollback: 1 << 20, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(80, 32)
	group := "hit start\r\n" + strings.Repeat("hit\r\n", 574) + "hit end\r\n"
	term.Feed([]byte(group + "hit\r\nseparator\r\n" + group))
	n := findNavigation{term: term, query: "hit", selected: 20}
	if got := n.seek(0); got != "20 / 1153" {
		t.Fatal("fixture", got, term.Viewport())
	}
	term.ScrollToRow(0)
	n.seek(0)
	before := term.Viewport()
	term.Feed([]byte("hit\r\nother\r\n"))
	after := term.Viewport()
	if before.Total != 1155 || after.Total != 579 || after.Top != 0 || strings.Contains(term.Text(), "separator") {
		t.Fatal("expected one VT page evicted", before, after)
	}
	if got := n.seek(0); got != "21 / 577" {
		t.Fatal("lost result on page eviction", got)
	}
	n.seek(1)
	if v := term.Viewport(); v.Top+v.Rows/2 != 555 {
		t.Fatal("wrong next occurrence", v)
	}
}
