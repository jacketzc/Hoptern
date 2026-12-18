package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateAndRebind(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"Version":1,"Settings":{"Zoom":125,"Points":13,"Language":"zh","Theme":"dark"},"Profiles":[{"ID":"stable","Name":"lab","Host":"fixture.invalid","Port":22,"User":"tester","Group":"a/b","KeyPath":"/fixture/id"}]}`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	d, f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != 2 || len(d.Groups) != 2 || d.Settings.Zoom != 125 || d.Settings.Language != "zh" || d.Profiles[0].KeyPath != "/fixture/id" {
		t.Fatal("migration")
	}
	p := d.Profiles[0]
	p.Favorite = true
	d = d.With(p, false).RecentSuccess(p.ID).RecentSuccess(p.ID).RecentSuccess("temporary").AddGroup("empty")
	d, err = d.MoveGroup("a", "empty/x")
	if err != nil {
		t.Fatal(err)
	}
	d.Groups[0].Folded = true
	if err = d.Save(dir); err != nil {
		t.Fatal(err)
	}
	f.Close()
	d, f, err = Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p = d.Profiles[0]
	if !p.Favorite || len(d.Recent) != 1 || d.Recent[0] != "stable" || p.Group != "empty/x/b" || !d.Groups[0].Folded {
		t.Fatal("restart")
	}
	jump := Profile{ID: "jump", Host: "j.invalid", User: "tester", Port: 22}
	d = d.With(jump, false)
	p.JumpID = jump.ID
	p.Binding = d.Binding(p)
	p.CredentialRef = "ref"
	d = d.With(p, false)
	jump.JumpID = p.ID
	if d.ValidJump(jump) {
		t.Fatal("cycle")
	}
	jump.JumpID = ""
	jump.User = "another"
	d = d.With(jump, false).Reconcile()
	if len(d.Retired) != 1 || d.Profiles[0].CredentialRef != "" {
		t.Fatal("stale credential")
	}
	if len(d.Drop(p).Recent) != 0 {
		t.Fatal("stale recent")
	}
}
