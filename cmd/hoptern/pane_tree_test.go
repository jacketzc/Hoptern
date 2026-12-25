package main

import "testing"

func TestPaneStripReorder(t *testing.T) {
	tabs := []byte("abc1de2")
	moveStripBlock(tabs, 0, 3, 4, 6)
	if string(tabs) != "1deabc2" {
		t.Fatal("right across groups")
	}
	moveStripBlock(tabs, 3, 6, 0, 1)
	if string(tabs) != "abc1de2" {
		t.Fatal("left to standalone")
	}
	moveStripBlock(tabs, 3, 4, 4, 6)
	if string(tabs) != "abcde12" {
		t.Fatal("standalone split group")
	}
}

func TestPaneLayoutEdits(t *testing.T) {
	root := (&paneTree[int]{leaf: 1}).split(1, 2, paneRight)
	if root.vertical || root.first.leaf != 1 || root.second.leaf != 2 || root.percent != 50 {
		t.Fatal("right split")
	}
	if !root.fits(486, 120, 6) || root.fits(485, 120, 6) || root.fits(486, 119, 6) || !root.fits(481, 120, 1) {
		t.Fatal("minimum size or divider ignored")
	}
	root.percent = 40
	left := root.split(1, 3, paneTop)
	four := left.split(2, 4, paneBottom)
	if four.first != left.first || four.second == left.second || root.first.leaf != 1 || four.percent != 40 {
		t.Fatal("unrelated branch or ratio changed")
	}
	if !four.first.vertical || four.first.first.leaf != 3 || four.second.second.leaf != 4 {
		t.Fatal("nested orientation")
	}
	if !four.fits(606, 246, 6) || four.fits(605, 246, 6) || four.fits(606, 245, 6) {
		t.Fatal("nested fit")
	}
	if got, ok := four.neighbor(2); !ok || got != 4 {
		t.Fatal("wrong focus after close")
	}
	if got := four.replace(3, nil); got.first.leaf != 1 || got.second != four.second || got.percent != 40 {
		t.Fatal("did not promote sibling")
	}
	move := four.replace(3, nil).split(4, 3, paneLeft)
	if move.second.second.first.leaf != 3 || move.second.second.second.leaf != 4 {
		t.Fatal("nested move")
	}
	reconnect := move.replace(3, &paneTree[int]{leaf: 5})
	if reconnect.second.second.first.leaf != 5 || reconnect.percent != 40 || reconnect.replace(6, nil) != reconnect {
		t.Fatal("reconnect or stale reference")
	}
	if got, ok := move.neighbor(1); !ok || got != 2 {
		t.Fatal("neighbor subtree")
	}
	if got := root.replace(2, nil); got.leaf != 1 || got.first != nil {
		t.Fatal("last pair")
	}
}

func TestPaneDropEdges(t *testing.T) {
	for _, tc := range []struct {
		x, y float32
		want paneEdge
	}{
		{0, 100, paneLeft}, {398, 100, paneRight}, {200, 5, paneTop}, {200, 199, paneBottom},
		{150, 75, noEdge}, {200, 100, noEdge}, {-1, 170, noEdge}, {400, 1, noEdge}, {1, 200, noEdge},
		{350, 190, paneBottom}, {390, 160, paneRight},
	} {
		if got := dropEdge(tc.x, tc.y, 400, 200); got != tc.want {
			t.Fatalf("at %v,%v got %v want %v", tc.x, tc.y, got, tc.want)
		}
	}
	if dropEdge(0, 0, 0, 0) != noEdge {
		t.Fatal("empty pane")
	}
}

func TestPaneStripBudget(t *testing.T) {
	for _, gap := range []float32{0, stripGap} {
		for _, headers := range [][]bool{
			{false, false, false}, {true, false, false, true, false, false, false}, {true, true, true, true}, {true, false, true, false, false, false, true, false},
		} {
			for active := range headers {
				for width := float32(1); width <= 1200; width++ {
					ws := stripWidths(width, headers, active, gap)
					var used float32
					for i, w := range ws {
						if w == 0 {
							continue
						}
						if used > 0 {
							used += gap
						}
						used += w
						if w < 0 || w > 200 || headers[i] && w < min(width, 32) {
							t.Fatalf("invalid width at %v: %v", width, ws)
						}
					}
					if used > width+.01 || ws[active] < min(56, width) {
						t.Fatalf("budget %v gap %v active %d widths %v", width, gap, active, ws)
					}
				}
			}
		}
	}
	ws := stripWidths(308, []bool{false, false, false}, 1, 4)
	if ws[0] != 100 || ws[1] != 100 || ws[2] != 100 {
		t.Fatal("Islands spacing", ws)
	}
}
