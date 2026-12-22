package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/xshell"
)

func TestImportXshellBatch(t *testing.T) {
	rows := []xshell.Record{
		{Profile: profile.Profile{ID: "edge", Name: "入口", Host: "jump.invalid", User: "test", Port: 22}, NeedsAuth: true},
		{Profile: profile.Profile{ID: "target", Name: "dest", Group: "组/子组", Host: "target.invalid", Port: 2022}, NeedsJump: true},
		{Problem: "protocol"},
	}
	v := newImportView(fromXshell(rows))
	if _, err := v.snapshot().selection(); err == nil {
		t.Fatal("accepted unresolved user and route")
	}
	v.batch["target"].Set(true)
	v.method.Set("password")
	v.user.Set("user")
	v.secret.Set("synthetic")
	if err := v.editBatch(); err != nil {
		t.Fatal(err)
	}
	if _, err := v.snapshot().selection(); err == nil {
		t.Fatal("silently changed to direct route")
	}
	v.batch["target"].Set(true)
	v.jump.Set("edge")
	v.method.Set("")
	if err := v.editBatch(); err != nil {
		t.Fatal(err)
	}
	v.checked["edge"].Set(false)
	b, err := v.snapshot().selection()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := b.Plan(profile.Data{}, profile.Skip)
	if err != nil {
		t.Fatal(err)
	}
	q, ok := plan.Data.Find(plan.IDs["target"])
	if !ok || q.JumpID != plan.IDs["edge"] || q.Group != "Xshell/组/子组" || q.User != "user" || len(v.request().auth) > 0 {
		t.Fatal("batch change did not isolate edits or invalidate old secret")
	}
	if err := validateImport(plan.Data); err != nil {
		t.Fatal(err)
	}
	if remote.Validate(destination(plan.Data, q)) == nil {
		t.Fatal("pending authentication could connect")
	}
}

func TestImportSecretPolicy(t *testing.T) {
	base := importFixture()
	p := base.Profiles[0]
	b := base.Backup(profile.BackupParts{Profiles: true})
	v := newImportView(importSource{Payload: archive.Payload{Backup: b, Auth: map[string]archive.Secret{p.ID: {Password: "synthetic"}}}})
	for _, mode := range []profile.DuplicatePolicy{profile.Skip, profile.Rename, profile.Overwrite} {
		plan, err := b.Plan(base, mode)
		if err != nil {
			t.Fatal(err)
		}
		for _, allow := range []bool{true, false} {
			v.replaceSecrets.Set(allow)
			for _, configOnly := range []bool{true, false} {
				v.configOnly.Set(configOnly)
				secrets, keys := v.request().resolve(plan, base)
				want := !configOnly && (mode == profile.Rename || mode == profile.Overwrite && allow)
				if (secrets[plan.IDs[p.ID]] != "") != want || len(keys) != 0 || mode == profile.Rename && secrets[p.ID] != "" {
					t.Fatal("credential policy violated", mode, allow, configOnly)
				}
			}
		}
	}
}

func TestImportTreeDrop(t *testing.T) {
	a, w := fixtureWindow(t)
	file := filepath.Join(t.TempDir(), "example.xsh")
	if err := os.WriteFile(file, []byte("[Session_Info]\nVersion=8.0\n[Connection]\nProtocol=SSH\nHost=example.invalid\nUserName=user\nAuthMethod=password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.importFiles([]string{file})
	wait := func(condition func() bool) {
		t.Helper()
		for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
			w.Frame()
			if condition() {
				return
			}
		}
		t.Fatal("import timed out")
	}
	wait(func() bool { return a.modal.Peek() })
	w.Frame()
	if err := w.Click("Import"); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return !a.writing && !a.modal.Peek() })
	if len(a.data.Profiles) != 1 || a.data.Profiles[0].Group != "Xshell" || len(a.tabs) != 0 {
		t.Fatal("unexpected drop result")
	}
}

func TestImportExplicitRoute(t *testing.T) {
	v := newImportView(fromXshell([]xshell.Record{{Profile: profile.Profile{ID: "a", Host: "example.invalid", User: "test", Port: 22, Auth: "agent"}, NeedsJump: true}}))
	if _, err := v.snapshot().selection(); err == nil {
		t.Fatal("route not blocked")
	}
	v.batch["a"].Set(true)
	v.jump.Set(directImport)
	if err := v.editBatch(); err != nil {
		t.Fatal(err)
	}
	b, err := v.snapshot().selection()
	if err != nil || len(b.Profiles) != 1 || b.Profiles[0].JumpID != "" || v.jump.Peek() != "" {
		t.Fatal("explicit route was not scoped to this batch", err)
	}
}
