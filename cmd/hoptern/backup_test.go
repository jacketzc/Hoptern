package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
)

func importFixture() profile.Data {
	p := profile.Profile{ID: "fixture", Name: "Example", User: "user", Host: "fixture.invalid", Port: 22, Favorite: true}
	r := profile.Mapping{ID: "rule", ProfileID: p.ID, Name: "Proxy", Kind: profile.SOCKS, ListenIP: "127.0.0.1", Port: 1080, OnLaunch: true, OnConnect: true}
	return profile.Data{Version: 2, Profiles: []profile.Profile{p}, Mappings: []profile.Mapping{r}}
}

func TestBackupForeignPaths(t *testing.T) {
	dir := t.TempDir()
	d := importFixture()
	d.Settings = profile.Settings{WorkspaceLayout: "Islands", HistoryMiB: 10, Zoom: 100, Points: 12, GlobalTransfers: 4, HostTransfers: 2, Notifications: "batch", LocalDir: filepath.Join(dir, "missing")}
	foreign := `C:\Keys\id`
	if runtime.GOOS == "windows" {
		foreign = "/keys/id"
	}
	d.Profiles[0].KeyPath = foreign
	b := d.Backup(profile.BackupParts{Profiles: true, Preferences: true})
	if saveBackup(filepath.Join(dir, "profiles.json"), b, dir) == nil {
		t.Fatal("active store accepted")
	}
	file := filepath.Join(dir, "backup.json")
	if err := saveBackup(file, b); err != nil {
		t.Fatal(err)
	}
	b, err := readBackup(file)
	if err != nil {
		t.Fatal(err)
	}
	paths := missingPaths(b)
	if len(paths) != 2 || paths[0].name != foreign || !paths[1].directory {
		t.Fatal("missing or foreign paths dropped")
	}
	if _, err = replacePaths(b, map[backupPath]string{paths[0]: dir}); err == nil {
		t.Fatal("folder accepted as key")
	}
	key := filepath.Join(dir, "key")
	if err = os.WriteFile(key, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	fixed, err := replacePaths(b, map[backupPath]string{paths[0]: key, paths[1]: dir})
	if err != nil || fixed.Profiles[0].KeyPath != key || fixed.Preferences.LocalDir != dir || len(missingPaths(b)) != 2 {
		t.Fatal("replacement invalid or mutated source", err)
	}
}

func TestBackupActiveGuard(t *testing.T) {
	base := importFixture()
	p, r := base.Profiles[0], base.Mappings[0]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &app{data: base, runs: map[string]*mappingRun{r.ID: {rule: r, cancel: cancel}}}
	p.Host = "replacement.invalid"
	r.Port++
	if !a.importBusy(base.WithMapping(r, false)) {
		t.Fatal("changed active rule")
	}
	next := base.With(p, false)
	if !a.importBusy(next) {
		t.Fatal("retargeted live mapping")
	}
	delete(a.runs, r.ID)
	if !a.importBusy(next) {
		t.Fatal("retargeted automatic rule")
	}
	next.Mappings = nil
	a.tabs = []*tab{{p: p}}
	if !a.importBusy(next) {
		t.Fatal("retargeted open tab")
	}
	a.tabs = nil
	if ctx.Err() != nil || a.importBusy(next) {
		t.Fatal("preview interfered with independent activity")
	}
}

func TestBackupUIImport(t *testing.T) {
	a, w := fixtureWindow(t)
	b := importFixture().Backup(profile.BackupParts{Profiles: true, Mappings: true, Favorites: true})
	b.Mappings[0].OnLaunch = true
	b.Mappings[0].OnConnect = true
	_, summary, err := b.Merge(a.data, profile.Skip)
	if err != nil {
		t.Fatal(err)
	}
	a.reviewBackup(b, summary, nil)
	w.Frame()
	if err := w.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if len(a.data.Profiles) > 0 || len(a.runs) > 0 {
		t.Fatal("cancel mutated app")
	}
	a.reviewBackup(b, summary, nil)
	w.Frame()
	if err := w.Click("Import"); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(time.Millisecond * 5) {
		w.Frame()
		if a.writing || a.modal.Peek() {
			continue
		}
		if len(a.tabs) != 0 || len(a.runs) != 0 || len(a.data.Profiles) != 1 || !a.data.Profiles[0].Favorite || len(a.data.Mappings) != 1 || a.data.Mappings[0].OnLaunch || a.data.Mappings[0].OnConnect {
			t.Fatal("import started a connection or lost data")
		}
		if _, err := os.Stat(filepath.Join(a.dir, "profiles.json")); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("import did not finish")
}

func TestBackupWriteFailure(t *testing.T) {
	a, w := fixtureWindow(t)
	b := importFixture().Backup(profile.BackupParts{Profiles: true})
	a.reviewBackup(b, profile.BackupSummary{New: 1}, nil)
	w.Frame()
	if err := os.Mkdir(filepath.Join(a.dir, "profiles.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := w.Click("Import"); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(time.Millisecond * 5) {
		w.Frame()
		if a.writing {
			continue
		}
		if !a.modal.Peek() || len(a.data.Profiles) > 0 || !w.HasText("Original configuration retained") {
			t.Fatal("write failure did not preserve original")
		}
		return
	}
	t.Fatal("write did not finish")
}

func TestBackupShortcutCompatibility(t *testing.T) {
	d := importFixture()
	d.Settings.Keys = map[string]string{}
	for _, cmd := range allCommands {
		d.Settings.Keys[cmd.id] = binding(nil, cmd).Accelerator()
	}
	if err := validateImport(d); err != nil {
		t.Fatal("current preferences rejected", err)
	}
	for _, cmd := range fileCommands {
		delete(d.Settings.Keys, cmd.id)
	}
	if err := validateImport(d); err != nil {
		t.Fatal("legacy preferences rejected", err)
	}
	d.Settings.Keys["refresh"] = "not-a-shortcut"
	if validateImport(d) == nil {
		t.Fatal("invalid binding accepted")
	}
	d.Settings.Keys["refresh"] = "F6"
	if validateImport(d) == nil {
		t.Fatal("duplicate binding accepted")
	}
}
