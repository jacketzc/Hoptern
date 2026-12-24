package main

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/sshconfig"
)

func TestGroupCreateConnection(t *testing.T) {
	a, w := fixtureWindow(t)
	before := profile.Profile{ID: "old", Name: "Existing", Group: "parent/child", Favorite: true}
	a.data = a.data.With(before, false).RecentSuccess(before.ID)
	a.data.Groups[1].Folded = true
	for i := range 35 {
		a.data = a.data.AddGroup(fmt.Sprintf("filler-%d", i))
	}
	a.data.Groups = append(a.data.Groups, profile.Group{Path: "target", Folded: true}, profile.Group{Path: "target/deep", Folded: true})
	a.selected.Set(before.ID)
	bump(a.treeRev)
	w.Frame()
	original := slices.Clone(a.data.Groups)
	checkUnchanged := func() {
		t.Helper()
		if !slices.Equal(a.data.Groups, original) || len(a.data.Profiles) != 1 || a.selected.Peek() != before.ID || len(a.tabs) != 0 || a.testing != nil {
			t.Fatal("draft changed the tree or opened a connection")
		}
	}
	open := func(label, path string) {
		t.Helper()
		if err := w.RightClick(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		checkUnchanged()
		if menu := w.Menu(); len(menu) == 0 || menu[0] != "New connection…" {
			t.Fatal("missing first group action")
		}
		if err := w.ChooseMenuItem("New connection…"); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		// Read the editable field through the tester's private clipboard.
		r, ok := w.Find("Group")
		if !ok {
			t.Fatal("missing group field")
		}
		w.ClickAt(ui.Point{X: r.X + r.W + 40, Y: r.Center().Y})
		w.SetClipboard("")
		w.Key(ui.Ctrl, ui.KeyA)
		w.Key(ui.Ctrl, ui.KeyC)
		if w.Clipboard() != path {
			t.Fatal("editor did not prefill the full group path")
		}
	}
	open("parent", "parent")
	jumpClick(t, w, "Cancel")
	checkUnchanged()
	open("child", "parent/child")
	jumpType(t, w, "Name", "Saved connection")
	jumpType(t, w, "Host", "127.0.0.1")
	jumpType(t, w, "Username", "tester")
	jumpType(t, w, "Group", "target//invalid")
	jumpClick(t, w, "Save")
	if !a.modal.Peek() {
		t.Fatal("invalid group accepted")
	}
	checkUnchanged()
	jumpType(t, w, "Group", "target/deep/new")
	jumpClick(t, w, "Save")
	w.Frame()
	saved, ok := a.data.Find(a.selected.Peek())
	if !ok || saved.Group != "target/deep/new" || saved.Name != "Saved connection" || a.selectedRow.Peek() != (treeRow{saved.ID, treeProfile}) || len(a.tabs) != 0 || a.testing != nil {
		t.Fatal("save failed to select only the new connection")
	}
	if !a.data.Groups[1].Folded {
		t.Fatal("expanded original group after changing destination")
	}
	for _, g := range a.data.Groups {
		if inGroup(saved.Group, g.Path) && g.Folded {
			t.Fatal("destination still folded")
		}
	}
	if r, ok := w.Find(saved.Name); !ok || r.Y < a.search.Bounds().Y || r.Y+r.H > 720-statusHeight {
		t.Fatal("saved profile was not scrolled into view")
	}
}

func TestGroupCreateEntryPoints(t *testing.T) {
	for _, label := range []string{sshconfig.Group, "Recent", "Favorites"} {
		t.Run(label, func(t *testing.T) {
			a, w := fixtureWindow(t)
			a.data = a.data.With(profile.Profile{ID: "old", Name: "Old", Favorite: true}, false).RecentSuccess("old")
			bump(a.treeRev)
			w.Frame()
			if err := w.RightClick(label); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(w.Menu(), "New connection…") {
				t.Fatal("virtual group offers creation")
			}
		})
	}
	a, w := fixtureWindow(t)
	jumpClick(t, w, "New connection")
	if !w.HasText("New SSH connection") {
		t.Fatal("new connection button")
	}
	jumpClick(t, w, "Cancel")
	w.Key(ui.Ctrl|ui.Shift, ui.KeyN)
	w.Frame()
	if !w.HasText("New SSH connection") || len(a.tabs) != 0 {
		t.Fatal("new connection shortcut")
	}
}
