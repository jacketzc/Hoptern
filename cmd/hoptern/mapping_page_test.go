package main

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestMappingPageReturnKeepsFilter(t *testing.T) {
	a, w := fixtureWindow(t)
	first := profile.Profile{ID: "first", Name: "First profile", Host: "127.0.0.1", User: "tester", Port: 22}
	second := profile.Profile{ID: "second", Name: "Second profile", Host: "127.0.0.1", User: "tester", Port: 22}
	a.data.Profiles = []profile.Profile{first, second}
	a.data.Mappings = []profile.Mapping{
		{ID: "first-rule", Name: "First rule", ProfileID: first.ID},
		{ID: "second-rule", Name: "Second rule", ProfileID: second.ID},
	}

	a.openMappings(first.ID)
	w.Frame()
	mappings := a.current.Peek()
	mappings.mappingMarks["first-rule"].Set(true)
	a.current.Set(nil)
	w.Frame()

	a.openMappings("")
	w.Frame()
	if a.current.Peek() != mappings || mappings.mappingFilter.Peek() != first.ID ||
		!mappings.mappingMarks["first-rule"].Peek() || !w.HasExactText("First rule") || w.HasExactText("Second rule") {
		t.Fatal("general entry did not restore the mapping tab, filter and selection")
	}

	a.openMappings(second.ID)
	w.Frame()
	if a.current.Peek() != mappings || mappings.mappingFilter.Peek() != second.ID ||
		!w.HasExactText("Second rule") || w.HasExactText("First rule") {
		t.Fatal("profile entry did not switch the mapping filter")
	}

	jumpClick(t, w, a.mappingProfile(second.ID))
	jumpClick(t, w, "All profiles")
	if mappings.mappingFilter.Peek() != "" || !mappings.mappingMarks["first-rule"].Peek() ||
		!w.HasExactText("First rule") || !w.HasExactText("Second rule") {
		t.Fatal("explicit All profiles did not clear the filter and retain selection")
	}
}

func TestMappingPageScroll(t *testing.T) {
	a, w := fixtureWindow(t)
	w.Resize(840, 580)
	for i := range 60 {
		name := fmt.Sprintf("Rule %02d", i)
		a.data.Mappings = append(a.data.Mappings, profile.Mapping{ID: name, Name: name, Kind: profile.Local, ListenIP: loopIP, Port: 3000 + i})
	}
	a.openMappings("")
	w.Frame()
	w.Frame()
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := w.Find(label)
		if !ok {
			t.Fatal("missing", label)
		}
		return r
	}
	bar, header, row := find("New mapping"), find("Name"), find("Rule 00")
	w.Scroll(row.Center(), 0, 210)
	w.Frame()
	if find("New mapping") != bar || find("Name") != header || find("Rule 05").Y != row.Y {
		t.Fatal("expected only mapping rows to move", header, find("Name"), row, find("Rule 05"))
	}
	w.Scroll(row.Center(), 80, 0)
	w.Frame()
	if dx := header.X - find("Name").X; dx <= 0 || row.X-find("Rule 05").X != dx || find("New mapping") != bar {
		t.Fatal("header and rows must pan together", dx, find("Rule 05"))
	}
	tab := a.current.Peek()
	tab.mappingMarks["Rule 05"].Set(true)
	a.data.Settings.WorkspaceLayout = "Classic"
	a.preferences()
	w.Resize(1253, 725)
	w.Frame()
	w.Frame()
	if offset := tab.view.Bounds().X + tab.view.Bounds().W - find("Actions").X; offset < 70 || offset > 90 {
		t.Fatal("actions misaligned at wide width", offset)
	}
	if !tab.mappingMarks["Rule 05"].Peek() || find("Rule 05").X != find("Name").X {
		t.Fatal("layout switch lost selection or column alignment")
	}
}

func TestMappingPageNarrowEmpty(t *testing.T) {
	a, w := fixtureWindow(t)
	w.Resize(800, 520)
	a.openMappings("")
	w.Frame()
	for _, layout := range []string{"Islands", "Classic"} {
		for _, zoom := range []int{100, 125, 150, 200} {
			a.data.Settings.WorkspaceLayout = layout
			a.data.Settings.Zoom = zoom
			a.preferences()
			w.Frame()
			w.Frame()
			page := a.current.Peek().view.Bounds()
			for _, label := range []string{"New mapping", "Stop selected", "Start selected", "Name", "Create and save an SSH profile first."} {
				r, ok := w.Find(label)
				scale := float32(zoom) / 100
				if !ok || r.Empty() || r.X < page.X*scale-1 || r.X+r.W > (page.X+page.W)*scale+1 || r.Y+r.H > (page.Y+page.H)*scale+1 {
					t.Errorf("%s %d%% %q outside page: %v %v", layout, zoom, label, r, page)
				}
			}
		}
	}
}
