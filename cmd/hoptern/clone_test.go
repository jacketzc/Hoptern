package main

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/sshconfig"
)

func TestCloneFromSavedProfileMenu(t *testing.T) {
	a, w := fixtureWindow(t)
	key := filepath.Join(t.TempDir(), "id_ed25519")
	p := profile.Profile{
		ID: "saved-1", Name: "server-a", Group: "prod", Host: "192.0.2.10", Port: 2222,
		User: "ops", Auth: "key", KeyPath: key, CredentialRef: "ref", Binding: "bind", Favorite: true,
	}
	a.data = a.data.With(p, false)
	bump(a.treeRev)
	w.Frame()

	if err := w.RightClick("server-a"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(w.Menu(), "Clone") {
		t.Fatalf("Clone missing from profile menu: %v", w.Menu())
	}
	if err := w.ChooseMenuItem("Clone"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !a.modal.Peek() || !w.HasText("New SSH connection") {
		t.Fatal("clone did not open the new-connection editor")
	}
	if err := w.Click("Save"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if len(a.data.Profiles) != 2 {
		t.Fatalf("want 2 profiles after clone, got %d", len(a.data.Profiles))
	}
	var cloned profile.Profile
	for _, v := range a.data.Profiles {
		if v.ID != p.ID {
			cloned = v
		}
	}
	if cloned.ID == "" || cloned.Name != "server-a · Copy" || cloned.Host != "192.0.2.10" || cloned.Port != 2222 || cloned.User != "ops" || cloned.Group != "prod" || cloned.KeyPath != key {
		t.Fatalf("cloned profile lost settings: %+v", cloned)
	}
	if cloned.CredentialRef != "" || cloned.Binding != "" || cloned.Favorite {
		t.Fatalf("cloned profile carried saved state: %+v", cloned)
	}
}

func TestCloneFromSSHConfigMenu(t *testing.T) {
	a, w := fixtureWindow(t)
	a.sshConfigFolded = false
	key := filepath.Join(t.TempDir(), "id_ed25519")
	v := profile.Profile{
		ID: sshconfig.ID("MixedCaseHost"), Name: "MixedCaseHost", Group: sshconfig.Group,
		Host: "192.0.2.20", Port: 2222, User: "tester", Auth: "key", KeyPath: key,
		JumpID: sshconfig.ID("jump"),
	}
	a.sshConfigs = []profile.Profile{v}
	bump(a.treeRev)
	w.Frame()

	if err := w.RightClick("MixedCaseHost"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(w.Menu(), "Clone") {
		t.Fatalf("Clone missing from SSH config menu: %v", w.Menu())
	}
	if err := w.ChooseMenuItem("Clone"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !a.modal.Peek() || !w.HasText("New SSH connection") {
		t.Fatal("clone did not open the new-connection editor")
	}
	if err := w.Click("Save"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if len(a.data.Profiles) != 1 {
		t.Fatalf("want 1 saved profile after clone, got %d", len(a.data.Profiles))
	}
	cloned := a.data.Profiles[0]
	if cloned.Name != "MixedCaseHost · Copy" || cloned.Host != "192.0.2.20" || cloned.Port != 2222 || cloned.User != "tester" || cloned.KeyPath != key {
		t.Fatalf("cloned config profile lost settings: %+v", cloned)
	}
	if cloned.Group != "" || cloned.JumpID != "" || cloned.CredentialRef != "" || cloned.Binding != "" {
		t.Fatalf("cloned config profile carried virtual or saved state: %+v", cloned)
	}
}

func TestSSHConfigGroupFoldedByDefault(t *testing.T) {
	a, w := fixtureWindow(t)
	a.sshConfigs = []profile.Profile{{
		ID: sshconfig.ID("fixture-host"), Name: "fixture-host", Group: sshconfig.Group,
		Host: "192.0.2.10", Port: 22, User: "tester",
	}}
	bump(a.treeRev)
	w.Frame()
	if !a.sshConfigFolded {
		t.Fatal("SSH config group should start folded")
	}
	if !w.HasText(sshconfig.Group) {
		t.Fatal("SSH config group label missing")
	}
	if w.HasText("fixture-host") {
		t.Fatal("SSH config hosts should not be expanded at startup")
	}
	if err := w.Click(sshconfig.Group); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !w.HasText("fixture-host") {
		t.Fatal("clicking the group did not expand its hosts")
	}
}

func TestConnectionsButtonOpensSidebar(t *testing.T) {
	a, w := fixtureWindow(t)
	a.sidebar.Set(false)
	w.Frame()
	if w.Checked("Connections") {
		t.Fatal("Connections button should not be checked while sidebar is hidden")
	}
	if err := w.Click("Connections"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !a.sidebar.Peek() {
		t.Fatal("Connections button did not open the sidebar")
	}
	if !w.Checked("Connections") {
		t.Fatal("Connections button should show checked style while sidebar is visible")
	}
	if err := w.Click("Connections"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if a.sidebar.Peek() || w.Checked("Connections") {
		t.Fatal("clicking Connections again should hide the sidebar and clear its active style")
	}
}
