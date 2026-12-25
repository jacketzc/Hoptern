package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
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
	mappingWait(t, w, func() bool { return !a.writing })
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

func TestGroupCreateRejectedWrite(t *testing.T) {
	a, w := fixtureWindow(t)
	a.data = a.data.With(profile.Profile{ID: "old", Name: "Existing", Group: "parent/child"}, false)
	a.data.Groups[0].Folded, a.data.Groups[1].Folded = true, true
	original := slices.Clone(a.data.Groups)
	a.selected.Set("old")
	bump(a.treeRev)
	w.Frame()
	if err := w.RightClick("parent"); err != nil {
		t.Fatal(err)
	}
	if err := w.ChooseMenuItem("New connection…"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	jumpType(t, w, "Host", "127.0.0.1")
	jumpType(t, w, "Username", "tester")
	jumpType(t, w, "Group", "parent/child/new")
	blocker := filepath.Join(a.dir, "profiles.json")
	if err := os.Mkdir(blocker, 0700); err != nil {
		t.Fatal(err)
	}
	jumpClick(t, w, "Save")
	mappingWait(t, w, func() bool { return !a.writing })
	if !a.modal.Peek() || !w.HasText("Save failed") || !slices.Equal(a.data.Groups, original) ||
		len(a.data.Profiles) != 1 || a.selected.Peek() != "old" || a.revealProfileID != "" || len(a.tabs) != 0 {
		t.Fatal("rejected write closed the draft, changed the tree or opened a session")
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	jumpClick(t, w, "Save")
	mappingWait(t, w, func() bool { return !a.writing })
	p, ok := a.data.Find(a.selected.Peek())
	if !ok || p.Group != "parent/child/new" || a.data.Groups[0].Folded || a.data.Groups[1].Folded ||
		a.modal.Peek() || len(a.tabs) != 0 || len(a.data.Profiles) != 2 {
		t.Fatal("retry failed to reveal the persisted draft")
	}
}

func TestGroupCreateWaitsForWriter(t *testing.T) {
	a, w := jumpEditor(t) // Paused writer, including during follow-up actions.
	a.data = a.data.With(profile.Profile{ID: "old", Name: "Existing", Group: "parent"}, false)
	a.data.Groups[0].Folded = true
	a.selected.Set("old")
	a.editProfile(profile.Profile{Group: "parent/child"}, profileEditorOptions{revealOnSave: true})
	w.Frame()
	jumpType(t, w, "Host", "127.0.0.1")
	jumpType(t, w, "Username", "tester")
	jumpClick(t, w, "Remember password on save")
	jumpClick(t, w, "Remember password on save")
	w.Key(ui.Shift, ui.KeyTab)
	w.Type(rand.Text())
	jumpClick(t, w, "Port mappings")
	jumpClick(t, w, "Save profile & manage mappings")
	if !a.writing || len(a.saves) != 1 || !a.modal.Peek() || a.selected.Peek() != "old" ||
		len(a.data.Profiles) != 1 || !a.data.Groups[0].Folded || a.revealProfileID != "" || len(a.tabs) != 0 {
		t.Fatal("draft published or continued before write completion")
	}
	req := <-a.saves
	if req.complete == nil || req.input != "" || req.id != "" || len(req.secrets) != 0 {
		t.Fatal("ordinary draft needs completion without any session credential")
	}
	a.saves <- req
	a.data = a.data.RecentSuccess("old")
	close(a.saves)
	a.writeLoop(&restoreVault{})
	a.saves = make(chan writeRequest, 1)
	w.Frame()
	w.Frame()
	p, ok := a.data.Find(a.selected.Peek())
	if !ok || p.Group != "parent/child" || a.data.Groups[0].Folded || a.revealProfileID != p.ID ||
		len(a.tabs) != 1 || a.tabs[0].mappingFilter.Peek() != p.ID || !slices.Equal(a.data.Recent, []string{"old"}) {
		t.Fatal("completed save lost reveal, recent connection or requested follow-up")
	}
	a.tabs[0].cancel()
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
