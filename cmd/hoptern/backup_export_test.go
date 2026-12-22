package main

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/credential"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func exportFixture() profile.Data {
	d := profile.Data{Version: 2}.AddGroup("组/子组").AddGroup("组/空组").AddGroup("组2")
	d = d.With(profile.Profile{ID: "one", Name: "One", Host: "service.invalid", Port: 2201, User: "tester", Group: "组/子组", Favorite: true}, false)
	return d.With(profile.Profile{ID: "two", Name: "Two", Host: "jump.invalid", User: "other", Port: 22, Group: "组2"}, false)
}

func TestBackupExportTree(t *testing.T) {
	d := exportFixture()
	check := func(n *exportNode, state ui.CheckState, wantIDs, wantGroups map[string]bool) {
		t.Helper()
		ids, groups := map[string]bool{}, map[string]bool{}
		if n.selection(ids, groups) != state || !maps.Equal(ids, wantIDs) || !maps.Equal(groups, wantGroups) {
			t.Fatalf("state %v, ids %v, groups %v", n.state.Peek(), ids, groups)
		}
	}
	tree := exportTree(d, nil, "组")
	check(tree, ui.CheckMixed, map[string]bool{"one": true}, map[string]bool{"组": true, "组/子组": true, "组/空组": true})
	for _, q := range []string{"one", "service.invalid:2201", "tester"} {
		if !tree.children[0].matches(q) || tree.children[1].matches(q) {
			t.Fatal("search scope")
		}
	}
	tree.selectMatching("tester", ui.CheckOff)
	check(tree, ui.CheckMixed, nil, map[string]bool{"组/空组": true})
	if tree.children[0].state.Peek() != ui.CheckMixed {
		t.Fatal("missing mixed state")
	}
	tree.selectMatching("jump", ui.CheckOn)
	check(tree, ui.CheckMixed, map[string]bool{"two": true}, map[string]bool{"组/空组": true, "组2": true})
	tree.selectMatching("", ui.CheckOff)
	check(tree, ui.CheckOff, nil, nil)
	tree.children[0].toggleGroup("tester")
	check(tree, ui.CheckMixed, map[string]bool{"one": true}, map[string]bool{"组/子组": true})
	tree.children[0].toggleGroup("tester")
	check(tree, ui.CheckOff, nil, nil)
	check(exportTree(d, map[string]bool{"one": true, "two": false, "sshconfig:virtual": true}, ""), ui.CheckMixed, map[string]bool{"one": true}, map[string]bool{"组/子组": true})
	check(exportTree(d, nil, ""), ui.CheckOn, map[string]bool{"one": true, "two": true}, map[string]bool{"组": true, "组/子组": true, "组/空组": true, "组2": true})
}

func TestBackupExportNames(t *testing.T) {
	d := exportFixture()
	date := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		ids              map[string]bool
		group            string
		prefs, encrypted bool
		want             string
	}{
		{nil, "", true, true, "Hoptern-Backup-20261222.hoptern"},
		{map[string]bool{"one": true, "two": true}, "", false, false, "Hoptern-Connections-20261222.json"},
		{map[string]bool{"one": true}, "", false, true, "One.hoptern"},
		{nil, "组/子组", false, false, "子组.json"},
		{nil, "组/空组", false, true, "空组.hoptern"},
	} {
		ids, groups := map[string]bool{}, map[string]bool{}
		exportTree(d, tt.ids, tt.group).selection(ids, groups)
		if got := exportFilename(d, ids, groups, tt.group, tt.prefs, tt.encrypted, date); got != tt.want {
			t.Errorf("got %q want %q", got, tt.want)
		}
	}
	for _, name := range []string{"CON", "com1.txt", "Lpt²", "NUL .json", "AUX.", "prn", "conin$"} {
		if !strings.HasPrefix(exportStem(name), "_") {
			t.Errorf("reserved name %q", name)
		}
	}
	name := exportStem("../a\\b:*?\"<>|\n\u202e" + strings.Repeat("组", 100) + " .")
	if !utf8.ValidString(name) || len(name) > 184 || strings.ContainsAny(name, "/\\:*?\"<>|\n\u202e") {
		t.Error("unsafe filename")
	}
}

func TestBackupExportPassword(t *testing.T) {
	eleven := strings.Repeat("界", 11)
	exact := eleven + " "
	if validExportPassword("", "") || validExportPassword(eleven, eleven) || validExportPassword(exact, " "+eleven) || !validExportPassword(exact, exact) || validExportPassword(exact+"é", exact+"e\u0301") {
		t.Fatal("password length, spaces or equality")
	}
}

func TestBackupExportConsent(t *testing.T) {
	d := exportFixture()
	d.Profiles[0].JumpID = "two"
	path := filepath.Join(t.TempDir(), "synthetic")
	for i := range d.Profiles {
		p := &d.Profiles[i]
		p.KeyPath = path
		p.CredentialRef = "fixture"
	}
	for i, p := range d.Profiles {
		d.Profiles[i].Binding = d.Binding(p)
	}
	b := d.Backup(profile.BackupParts{Profiles: true})
	ids := map[string]bool{"one": true}
	sources := exportSources(d, b, ids, []string{"two"}, false)
	if len(sources) != 1 || sources[0].ID != "one" {
		t.Fatal("automatic jump authorized by default")
	}
	if len(exportSources(d, profile.Backup{}, ids, nil, true)) != 0 {
		t.Fatal("reference-only export included credentials")
	}
	reads, gets := 0, 0
	get := func(_ context.Context, id, binding, ref string) (string, error) {
		p, ok := d.Find(id)
		if !ok || binding != d.Binding(p) || ref != p.CredentialRef {
			t.Fatal("wrong binding")
		}
		gets++
		return "synthetic", nil
	}
	read := func(file string) ([]byte, error) {
		if file != path {
			t.Fatal("unselected path")
		}
		reads++
		return []byte("fixture"), nil
	}
	out, c, err := gatherExport(t.Context(), d, b, sources, exportConsent{}, get, read)
	if err != nil || len(out.Auth)+len(out.Keys)+reads+gets != 0 || c != (exportCounts{}) {
		t.Fatal("default gathered secrets")
	}
	opts := exportConsent{keys: true, picked: map[string]string{path: path + "x"}}
	out, c, err = gatherExport(t.Context(), d, b, sources, opts, get, read)
	if err != nil || len(out.Auth)+reads+gets != 0 || c.missing != 1 {
		t.Fatal("wrong path accepted")
	}
	opts.picked[path] = path
	out, c, err = gatherExport(t.Context(), d, b, sources, opts, get, read)
	if err != nil || len(out.Auth) != 1 || out.Auth["one"].KeyID == "" || c.keys != 1 || gets != 0 {
		t.Fatal("jump or passphrase leaked")
	}
	sources = exportSources(d, b, ids, []string{"two"}, true)
	opts.phrases = true
	reads = 0
	out, c, err = gatherExport(t.Context(), d, b, sources, opts, get, read)
	if err != nil || reads != 1 || gets != 2 || len(out.Auth) != 2 || len(out.Keys) != 1 || out.Auth["one"].KeyID != out.Auth["two"].KeyID || c != (exportCounts{keys: 1, phrases: 2}) {
		t.Fatal("shared key or phrase association")
	}
	_, c, err = gatherExport(t.Context(), d, b, sources, opts, get, func(string) ([]byte, error) { return nil, profile.Invalid })
	if err != nil || c != (exportCounts{failed: 1, phrases: 2}) {
		t.Fatal("failed key counts")
	}
}

func TestBackupExportVaultFailures(t *testing.T) {
	d := profile.Data{}
	for _, id := range []string{"valid", "missing", "stale", "locked", "deleted", "agent", "interactive"} {
		p := profile.Profile{ID: id, CredentialRef: "fixture"}
		if id == "agent" || id == "interactive" {
			p.Auth = id
		}
		if id == "missing" {
			p.CredentialRef = ""
		}
		p.Binding = d.Binding(p)
		if id == "stale" {
			p.Host = "changed.invalid"
		}
		d.Profiles = append(d.Profiles, p)
	}
	b := d.Backup(profile.BackupParts{Profiles: true})
	calls := 0
	lookup := func(_ context.Context, id, _, _ string) (string, error) {
		calls++
		switch id {
		case "locked":
			return "", credential.ErrLocked
		case "deleted":
			return "", credential.ErrNotFound
		case "valid":
			return "fixture", nil
		default:
			t.Fatal("unbound or inappropriate lookup")
			return "", nil
		}
	}
	opts := exportConsent{passwords: true, keys: true, phrases: true}
	out, c, err := gatherExport(t.Context(), d, b, d.Profiles, opts, lookup, nil)
	if err != nil || len(out.Auth) != 1 || out.Auth["valid"].Password == "" || c != (exportCounts{passwords: 1, missing: 2, failed: 2}) {
		t.Fatal("incorrect vault summary")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out, c, err = gatherExport(ctx, d, b, d.Profiles, opts, lookup, nil)
	if err != context.Canceled || len(out.Auth) != 0 || calls != 3 || c != (exportCounts{}) {
		t.Fatal("lookup on cancellation")
	}
}

func awaitExport(t *testing.T, w *ui.Tester, ready func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		w.Frame()
		if ready() {
			return
		}
	}
	t.Fatal("export job did not complete")
}

func TestBackupExportDialog(t *testing.T) {
	a, w := fixtureWindow(t)
	d := exportFixture()
	d.Settings = a.data.Settings
	a.data = d
	a.sshConfigs = []profile.Profile{{ID: "sshconfig:virtual", Name: "Virtual"}}
	f := a.newExportForm(nil, "")
	f.showExport()
	ready := func() bool { return f.plan.Peek() != nil }
	awaitExport(t, w, ready)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	if !f.encrypted.Peek() || f.prefs.Peek() || !f.favorites.Peek() || !f.mappings.Peek() || len(f.plan.Peek().backup.Profiles) != 2 || f.passwords.Peek() || f.keys.Peek() || f.phrases.Peek() {
		t.Fatal("defaults")
	}
	click("Clear all")
	awaitExport(t, w, ready)
	if len(f.plan.Peek().ids) != 0 {
		t.Fatal("clear all")
	}
	click("Select all")
	awaitExport(t, w, ready)
	click("Next")
	click("Review")
	if f.problem.Peek().kind != failed {
		t.Fatal("empty password accepted")
	}
	click("Saved passwords")
	click("Private keys")
	click("Saved key passphrases")
	click("Show password")
	f.password.Set("fixture")
	f.confirm.Set("fixture")
	click("Encrypt backup (.hoptern)")
	if f.encrypted.Peek() || f.passwords.Peek() || f.keys.Peek() || f.phrases.Peek() || f.reveal.Peek() || f.password.Peek() != "" || f.confirm.Peek() != "" {
		t.Fatal("JSON retained secrets")
	}
	click("Review")
	if f.review.Peek() == nil || !w.HasText("Save as…") {
		t.Fatal("missing JSON summary")
	}
	click("Back")
	click("Encrypt backup (.hoptern)")
	click("Saved passwords")
	click("Scope and contents")
	click("SSH profiles and groups")
	awaitExport(t, w, ready)
	if f.passwords.Peek() || len(f.plan.Peek().backup.Profiles) > 0 {
		t.Fatal("profile deselection retained consent")
	}
	click("Cancel")
	if a.modal.Peek() || f.ctx.Err() == nil || a.writing {
		t.Fatal("export not cancelled")
	}
}
