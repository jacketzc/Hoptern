package main

import (
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func reflowSearchWindow(t *testing.T) (*app, *tab, *ui.Tester) {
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
	return a, tab, w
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
}
