package main

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestGroupChoices(t *testing.T) {
	d := profile.Data{}
	for _, path := range []string{"Work/Dev", "Work/QA", "Lab", "", "Work/Dev"} {
		d = d.AddGroup(path)
	}
	var got []string
	for _, g := range d.Groups {
		got = append(got, g.Path)
	}
	if !slices.Equal(got, []string{"Work", "Work/Dev", "Work/QA", "Lab"}) {
		t.Fatal(got)
	}
}

func TestTabWidths(t *testing.T) {
	for _, space := range []float32{112, 384, 882, 1200} {
		for _, n := range []int{1, 2, 5, 13, 40} {
			active, other := tabWidths(space, n)
			if other <= 0 || active < other || active > 200 || active < 60 || active+float32(n-1)*other > space+.01 {
				t.Fatalf("space %g, %d tabs: active %g, others %g", space, n, active, other)
			}
		}
	}
}

func TestProfileTabNumbers(t *testing.T) {
	p := profile.Profile{ID: "one", Name: "dev"}
	var tabs []*tab
	for _, want := range []string{"dev", "dev · 2", "dev · 3"} {
		tab := &tab{p: p, ordinal: nextOrdinal(tabs, p.ID)}
		tabs = append(tabs, tab)
		if tab.title() != want || tab.p != p {
			t.Fatalf("got %q for %+v", tab.title(), tab.p)
		}
	}
	tabs = slices.Delete(tabs, 1, 2)
	if tabs[1].title() != "dev · 3" || nextOrdinal(tabs, p.ID) != 4 || nextOrdinal(tabs, "two") != 1 {
		t.Fatal("closing a sibling changed session numbering")
	}
}

func TestDisconnectScope(t *testing.T) {
	p := profile.Profile{ID: "one", Name: "dev"}
	a := &app{language: ui.NewSignal("en"), modal: ui.NewSignal(false)}
	for _, id := range []string{"one", "one", "one", "two"} {
		a.tabs = append(a.tabs, &tab{p: profile.Profile{ID: id, Name: p.Name}, failed: ui.NewSignal(false)})
	}
	a.tabs[0].failed.Set(true)
	if n := a.sessionCount(p.ID); n != 2 {
		t.Fatalf("expected two pending sessions, got %d", n)
	}
	a.requestDisconnect(p)
	if !a.modal.Peek() || len(a.dialogs) != 1 || a.sessionCount(p.ID) != 2 {
		t.Fatal("disconnect must wait for confirmation")
	}
}

func TestMoveTabPreservesShellNumbers(t *testing.T) {
	a, b, c := &tab{ordinal: 1}, &tab{ordinal: 1}, &tab{ordinal: 2}
	tabs := []*tab{a, b, c}
	if !moveTab(tabs, c, a) || !slices.Equal(tabs, []*tab{c, a, b}) || tabs[0].ordinal != 2 {
		t.Fatal("move left")
	}
	if !moveTab(tabs, c, b) || !slices.Equal(tabs, []*tab{a, b, c}) || moveTab(tabs, &tab{}, b) {
		t.Fatal("move right or stale source")
	}
}
