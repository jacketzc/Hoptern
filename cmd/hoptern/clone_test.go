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
	if !slices.Contains(w.Menu(), "Clone and edit…") {
		t.Fatalf("Clone missing from profile menu: %v", w.Menu())
	}
	if err := w.ChooseMenuItem("Clone and edit…"); err != nil {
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
	if !slices.Contains(w.Menu(), "Clone and edit…") {
		t.Fatalf("Clone missing from SSH config menu: %v", w.Menu())
	}
	if err := w.ChooseMenuItem("Clone and edit…"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !a.modal.Peek() || !w.HasText("New SSH connection") {
		t.Fatal("clone did not open the new-connection editor")
	}
	if !w.HasText("ProxyJump removed. Direct is selected. Choose Jump host to pick a saved profile.") {
		t.Fatal("missing route warning")
	}
	jumpClick(t, w, "Save")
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

func TestCopyResetsConsent(t *testing.T) {
	for _, action := range []string{"Quick copy", "Clone and edit…"} {
		t.Run(action, func(t *testing.T) {
			a, w := fixtureWindow(t)
			j := profile.Profile{ID: "j", Name: "gateway", Host: "127.0.0.1", Port: 22, User: "jump"}
			p := profile.Profile{ID: "old", Name: "source", Host: "127.0.0.1", Port: 22, User: "tester", Group: "dev", JumpID: j.ID, Favorite: true, CredentialRef: "ref", Binding: "binding", Legacy: true}
			p.Algorithms[1] = "aes256-ctr,aes128-cbc,aes128-ctr"
			p.Algorithms[3] = "ssh-rsa"
			p.Binding = a.data.With(j, false).Binding(p)
			a.data = a.data.With(j, false).With(p, false)
			bump(a.treeRev)
			w.Frame()
			if err := w.RightClick("source"); err != nil {
				t.Fatal(err)
			}
			if err := w.ChooseMenuItem(action); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			host := p.Host
			if action != "Quick copy" {
				host = "127.0.0.2"
				jumpType(t, w, "Host", host)
				jumpClick(t, w, "Save")
			}
			if len(a.data.Profiles) != 3 {
				t.Fatal("copy missing")
			}
			old, _ := a.data.Find(p.ID)
			if old != p {
				t.Fatal("source changed")
			}
			q := a.data.Profiles[2]
			if q.ID == "" || q.ID == p.ID || q.Host != host || q.JumpID != j.ID || q.Group != p.Group || q.Legacy || q.Binding != "" || q.CredentialRef != "" || q.Favorite || q.Algorithms != [5]string{1: "aes256-ctr,aes128-ctr"} {
				t.Fatal("unexpected copy", q)
			}
		})
	}
}

func TestCloneCancelAndPending(t *testing.T) {
	a, w := fixtureWindow(t)
	p := profile.Profile{ID: sshconfig.ID("direct"), Name: "direct", Host: "127.0.0.1", Port: 22, User: "tester", Group: sshconfig.Group}
	a.sshConfigs = []profile.Profile{p}
	a.cloneProfile(p)
	w.Frame()
	if w.HasText("ProxyJump removed. Direct is selected. Choose Jump host to pick a saved profile.") {
		t.Fatal("unexpected warning")
	}
	jumpClick(t, w, "Cancel")
	if len(a.data.Profiles) != 0 || a.sshConfigs[0] != p || a.modal.Peek() {
		t.Fatal("cancel changed profiles")
	}
	p.ID, p.Group, p.User, p.Auth, p.AuthHint = "draft", "", "", "pending", "key"
	a.data = a.data.With(p, false)
	a.cloneProfile(p)
	w.Frame()
	jumpClick(t, w, "Save")
	if len(a.data.Profiles) != 1 || !a.modal.Peek() || a.profileCopy(p).Method() != "pending" {
		t.Fatal("incomplete copy authorized")
	}
}
