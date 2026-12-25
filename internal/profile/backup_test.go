package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func portableFixture(t *testing.T) Data {
	t.Helper()
	dir := t.TempDir()
	d, f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	key := filepath.Join(dir, "id_fixture")
	if err = os.WriteFile(key, []byte("PRIVATE-BYTES"), 0600); err != nil {
		t.Fatal(err)
	}
	d.Settings.Language = "zh"
	d.Settings.LocalArgs = []string{"--login"}
	d.Settings.Keys = map[string]string{"new": "Ctrl+Shift+N"}
	d.Profiles = []Profile{
		{ID: "target", Name: "Target", User: "user", Host: "target.invalid", Port: 22, JumpID: "jump", Auth: "key", KeyPath: key, Favorite: true, Group: "Lab", CredentialRef: "SECRET-ID", Binding: "SECRET-BINDING"},
		{ID: "jump", Name: "Jump", User: "test", Host: "jump.invalid", Port: 2022},
	}
	d.Groups = []Group{{Path: "Lab", Folded: true}, {Path: "Empty"}}
	d.Mappings = []Mapping{{ID: "mapping", ProfileID: "target", Name: "Proxy", Kind: SOCKS, ListenIP: "127.0.0.1", Port: 1080, OnConnect: true, OnLaunch: true}}
	d.Recent = []string{"HISTORY"}
	d.Retired = []Retired{{Ref: "RETIRED-ID"}}
	return d
}

func TestBackupRoundTrip(t *testing.T) {
	original := portableFixture(t)
	raw, err := json.Marshal(original.Backup(BackupParts{true, true, true, true}))
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"PRIVATE-BYTES", "SECRET-ID", "SECRET-BINDING", "HISTORY", "RETIRED-ID", "CredentialRef", "Binding", "Retired", "Recent", `"Layout"`, "SidebarHidden", "SidebarWidth", "FileSplit"} {
		if bytes.Contains(raw, []byte(word)) {
			t.Fatalf("unexpected %s", word)
		}
	}
	b, err := DecodeBackup(raw)
	if err != nil {
		t.Fatal(err)
	}
	b.Mappings[0].OnLaunch = true
	b.Mappings[0].OnConnect = true
	next, summary, err := b.Merge(Data{Version: 2}, Skip)
	if err != nil || summary.New != 2 || summary.Mappings != 1 {
		t.Fatal(summary, err)
	}
	dir := t.TempDir()
	if err = next.Save(dir); err != nil {
		t.Fatal(err)
	}
	got, f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, j, r := got.Profiles[0], got.Profiles[1], got.Mappings[0]
	if p.ID == "target" || j.ID == "jump" || p.JumpID != j.ID || !p.Favorite || p.KeyPath != original.Profiles[0].KeyPath || p.CredentialRef != "" || p.Binding != "" || r.ID == "mapping" || r.ProfileID != p.ID || r.OnLaunch || r.OnConnect {
		t.Fatal("route, favorite, key, credential or activation state")
	}
	if !reflect.DeepEqual(got.Settings, original.Settings) || !reflect.DeepEqual(got.Groups, original.Groups) {
		t.Fatal("settings or empty groups lost")
	}
}

func TestBackupDuplicatesAndReferences(t *testing.T) {
	src := portableFixture(t)
	b := src.Backup(BackupParts{Profiles: true, Favorites: true, Mappings: true})
	base, _, err := b.Merge(Data{Version: 2, Settings: src.Settings}, Skip)
	if err != nil {
		t.Fatal(err)
	}
	base.Mappings[0].OnLaunch = true
	base.Profiles[0].Timeout = 80
	base.Profiles[0].CredentialRef = "local"
	base.Profiles[0].Binding = base.Binding(base.Profiles[0])
	before, _ := json.Marshal(base)
	skipped, s, err := b.Merge(base, Skip)
	if err != nil || s.Duplicate != 2 || s.DuplicateMappings != 1 || !reflect.DeepEqual(skipped, base) {
		t.Fatal("skip", s, err)
	}
	renamed, s, err := b.Merge(base, Rename)
	if err != nil || s.New != 2 || len(renamed.Mappings) != 2 || renamed.Profiles[2].Name != "Target (2)" || renamed.Profiles[2].JumpID != renamed.Profiles[3].ID || renamed.Mappings[1].ProfileID != renamed.Profiles[2].ID || !renamed.Profiles[2].Favorite {
		t.Fatal("rename", s, err)
	}
	replaced, _, err := b.Merge(base, Overwrite)
	if err != nil || replaced.Profiles[0].ID != base.Profiles[0].ID || replaced.Profiles[0].Timeout != 0 || replaced.Profiles[0].CredentialRef != "local" || replaced.Mappings[0].ID != base.Mappings[0].ID || replaced.Mappings[0].OnLaunch {
		t.Fatal("overwrite", err)
	}
	b.Profiles[1].Host = "changed.invalid"
	if _, _, err = b.Merge(base, Skip); !errors.Is(err, ErrReference) {
		t.Fatal("linked through unrelated jump", err)
	}
	changed, _, err := b.Merge(base, Overwrite)
	if err != nil || changed.Profiles[0].CredentialRef != "" || len(changed.Retired) != 1 {
		t.Fatal("credential remained valid after jump replacement", err)
	}
	after, _ := json.Marshal(base)
	if !bytes.Equal(before, after) {
		t.Fatal("preview mutated original data")
	}
}

func TestBackupPartial(t *testing.T) {
	src := portableFixture(t)
	only := src.Backup(BackupParts{Favorites: true, Mappings: true})
	raw, _ := json.Marshal(only)
	if bytes.Contains(raw, []byte("target.invalid")) || bytes.Contains(raw, []byte("KeyPath")) {
		t.Fatal("unexpected SSH profile")
	}
	if _, _, err := only.Merge(Data{}, Skip); !errors.Is(err, ErrReference) {
		t.Fatal("accepted unmatched partial import")
	}
	base, _, err := src.Backup(BackupParts{Profiles: true}).Merge(Data{Version: 2}, Skip)
	if err != nil || base.Profiles[0].Favorite || len(base.Mappings) > 0 {
		t.Fatal(err)
	}
	next, _, err := only.Merge(base, Skip)
	if err != nil || !next.Profiles[0].Favorite || next.Mappings[0].ProfileID != base.Profiles[0].ID {
		t.Fatal("partial restore", err)
	}
	base.Profiles[0].Host = "other.invalid"
	if _, _, err = only.Merge(base, Skip); !errors.Is(err, ErrReference) {
		t.Fatal("partial identity mismatch accepted")
	}
}

func TestBackupRejectsBrokenInput(t *testing.T) {
	d := portableFixture(t)
	for i, mutate := range []func(*Backup){
		func(b *Backup) { b.Version++ },
		func(b *Backup) { b.Profiles[0].ID = b.Profiles[1].ID },
		func(b *Backup) { b.Profiles[0].JumpID = "missing" },
		func(b *Backup) { b.Profiles[1].JumpID = "target" },
		func(b *Backup) { b.Favorites[0] = "missing" },
		func(b *Backup) { b.Mappings[0].ProfileID = "missing" },
		func(b *Backup) { b.Mappings = append(b.Mappings, b.Mappings[0]) },
		func(b *Backup) { b.Profiles[0].KeyPath = "relative" },
		func(b *Backup) { b.Preferences.Zoom = 0 },
		func(b *Backup) { b.Preferences.HistoryMiB = new(501) },
		func(b *Backup) { b.Preferences.HistoryMiB = new(0) },
		func(b *Backup) { b.Preferences.WorkspaceLayout = new("other") },
		func(b *Backup) { b.Preferences.GlobalTransfers = -1 },
	} {
		b := d.Backup(BackupParts{true, true, true, true})
		mutate(&b)
		raw, _ := json.Marshal(b)
		if _, err := DecodeBackup(raw); err == nil {
			t.Fatalf("mutation %d accepted", i)
		}
	}
	for _, raw := range []string{`{"Version":1,"Groups":[{"Path":"test"}],"Recent":[]}`, `{"Version":1,"Groups":[{"Path":"test"}]} {}`, `{"Version":1,"Profiles":[{"ID":"bad","Host":"x.invalid","User":"u","Port":22,"CredentialRef":"bad"}]}`} {
		if _, err := DecodeBackup([]byte(raw)); err == nil {
			t.Fatal("unknown or trailing data")
		}
	}
}

func TestBackupExportSelected(t *testing.T) {
	d := portableFixture(t)
	d.Profiles[1].Favorite = true
	d.Profiles = append(d.Profiles,
		Profile{ID: "other", Name: "Other", Group: "Lab", User: "u", Host: "other.invalid", Port: 22, Favorite: true},
		Profile{ID: "second", Name: "Second", User: "u", Host: "second.invalid", Port: 22, JumpID: "jump"})
	r := d.Mappings[0]
	r.ID, r.ProfileID = "jump-rule", "jump"
	d.Mappings = append(d.Mappings, r)
	d = d.AddGroup("Empty/空").AddGroup("Empty/omit")
	parts := BackupParts{Profiles: true, Favorites: true, Mappings: true}
	ids := map[string]bool{"target": true, "second": true, "jump": false, "other": false}
	groups := map[string]bool{"Lab": true, "Empty/空": true, "Empty/omit": false}
	b, added, err := d.ExportSelected(parts, ids, groups)
	if err != nil || !slices.Equal(added, []string{"jump"}) || ids["jump"] {
		t.Fatal("shared jump selection", err)
	}
	if len(b.Profiles) != 3 || b.Profiles[0].JumpID != "jump" || b.Profiles[1].ID != "jump" || b.Profiles[2].ID != "second" ||
		!slices.Equal(b.Groups, d.Groups[:3]) || !slices.Equal(b.Favorites, []string{"target"}) || b.Preferences != nil ||
		len(b.Mappings) != 1 || b.Mappings[0].ProfileID != "target" || b.Mappings[0].OnLaunch || b.Mappings[0].OnConnect {
		t.Fatal("selection widened or lost metadata")
	}
	raw, err := json.Marshal(b)
	if err != nil || bytes.Contains(raw, []byte("SECRET-")) || bytes.Contains(raw, []byte("other.invalid")) {
		t.Fatal("unexpected export fields", err)
	}
	if _, err = DecodeBackup(raw); err != nil {
		t.Fatal(err)
	}
	ids["jump"] = true
	explicit, added, err := d.ExportSelected(parts, ids, nil)
	if err != nil || len(added) != 0 || len(explicit.Mappings) != 2 || len(explicit.Favorites) != 2 {
		t.Fatal("explicit jump", err)
	}
	empty, added, err := d.ExportSelected(parts, nil, map[string]bool{"Empty": true})
	if err != nil || len(added)+len(empty.Profiles)+len(empty.Mappings)+len(empty.Favorites) != 0 ||
		!slices.Equal(empty.Groups, []Group{{Path: "Empty"}}) {
		t.Fatal("empty group", err)
	}
}

func TestBackupSelectedReferences(t *testing.T) {
	d := portableFixture(t)
	d.Profiles[1].Favorite = true
	parts := BackupParts{Mappings: true, Favorites: true}
	ids := map[string]bool{"target": true}
	only, added, err := d.ExportSelected(parts, ids, nil)
	if err != nil || len(added)+len(only.Profiles)+len(only.Groups) != 0 || len(only.References) != 1 ||
		only.References["target"] != d.reference(d.Profiles[0]) {
		t.Fatal("missing jump identity or excess export", err)
	}
	subset, added, err := d.Backup(parts).Subset(ids, "", false)
	if err != nil || len(added) != 0 || !reflect.DeepEqual(subset, only) {
		t.Fatal("partial subset", err)
	}
	base, err := d.Backup(BackupParts{Profiles: true}).Plan(Data{}, Skip)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := subset.Plan(base.Data, Skip)
	if err != nil || plan.IDs["target"] != base.IDs["target"] || !plan.Data.Profiles[0].Favorite ||
		len(plan.Data.Mappings) != 1 || plan.Data.Mappings[0].ProfileID != plan.IDs["target"] {
		t.Fatal("partial plan", err)
	}
	base.Data.Profiles[1].Host = "changed.invalid"
	if _, err = subset.Plan(base.Data, Skip); !errors.Is(err, ErrReference) {
		t.Fatal("partial import accepted changed jump", err)
	}
}

func TestBackupSubsetPlacement(t *testing.T) {
	d := portableFixture(t).AddGroup("Omit")
	d.Profiles = append(d.Profiles, Profile{ID: "omit", Group: "Omit", Host: "omit.invalid", User: "u", Port: 22, Favorite: true})
	b := d.Backup(BackupParts{true, true, true, true})
	before, _ := json.Marshal(b)
	ids := map[string]bool{"target": true, "omit": false}
	sub, added, err := b.Subset(ids, "新/Root", false)
	want := []Group{{Path: "新"}, {Path: "新/Root"}, {Path: "新/Root/Lab", Folded: true}, {Path: "新/Root/Empty"}}
	if err != nil || !slices.Equal(added, []string{"jump"}) || !slices.Equal(sub.Groups, want) ||
		len(sub.Profiles) != 2 || sub.Profiles[0].Group != "新/Root/Lab" || sub.Profiles[1].Group != "新/Root" ||
		!slices.Equal(sub.Favorites, []string{"target"}) || len(sub.Mappings) != 1 || sub.Preferences == nil {
		t.Fatal("prefix, filtering or empty group", err)
	}
	sub.Preferences.Keys["new"] = "changed"
	*sub.Preferences.EnterCopy = false
	*sub.Preferences.HistoryMiB = 500
	*sub.Preferences.WorkspaceLayout = "Classic"
	sub.Profiles[0].Name = "changed"
	sub.Mappings[0].Name = "changed"
	for _, prefix := range []string{"", "Imported"} {
		flat, _, err := b.Subset(ids, prefix, true)
		if err != nil || len(flat.Profiles) != 2 || flat.Profiles[0].Group != prefix || flat.Profiles[1].Group != prefix ||
			!slices.Equal(flat.Groups, Data{}.AddGroup(prefix).Groups) {
			t.Fatal("flatten", err)
		}
	}
	after, _ := json.Marshal(b)
	if !bytes.Equal(before, after) {
		t.Fatal("subset changed input")
	}
}

func TestBackupSelectionFailsClosed(t *testing.T) {
	d := portableFixture(t)
	parts := BackupParts{Profiles: true}
	ids := map[string]bool{"target": true}
	b := d.Backup(parts)
	for _, prefix := range []string{"/root", "a//b", "a/../b", "a/.", "a/", "x\x00", strings.Repeat("x", 4096)} {
		if _, _, err := b.Subset(ids, prefix, false); err == nil {
			t.Fatal("invalid or overlong destination")
		}
	}
	if _, _, err := b.Subset(map[string]bool{"missing": true}, "", false); err == nil {
		t.Fatal("unknown import ID")
	}
	if _, _, err := d.ExportSelected(parts, ids, map[string]bool{"missing": true}); err == nil {
		t.Fatal("unknown export group")
	}
	if _, _, err := d.ExportSelected(parts, map[string]bool{"target": false}, nil); err == nil {
		t.Fatal("empty export selection")
	}
	b.Profiles[0].JumpID = "missing"
	if _, _, err := b.Subset(map[string]bool{"jump": true}, "", true); err == nil {
		t.Fatal("filter hid a dangling jump")
	}
	for _, jump := range []string{"missing", "target", "sshconfig:virtual"} {
		d.Profiles[0].JumpID = jump
		d.Profiles[1].ID = "sshconfig:virtual"
		if _, _, err := d.ExportSelected(parts, ids, nil); err == nil {
			t.Fatal("invalid or virtual jump")
		}
	}
}

func TestBackupPlanIDs(t *testing.T) {
	b := portableFixture(t).Backup(BackupParts{Profiles: true, Favorites: true, Mappings: true})
	jump, _, err := b.Subset(map[string]bool{"jump": true}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	local, err := jump.Plan(Data{}, Skip)
	if err != nil {
		t.Fatal(err)
	}
	mixed, err := b.Plan(local.Data, Skip)
	if err != nil || mixed.Summary.New != 1 || mixed.Summary.Duplicate != 1 || len(mixed.Skipped) != 1 ||
		!mixed.Skipped["jump"] || mixed.IDs["jump"] != local.IDs["jump"] || mixed.Data.Profiles[1].JumpID != local.IDs["jump"] {
		t.Fatal("new profile using an existing jump", err)
	}
	local.Data.Profiles[0].Host = "changed.invalid"
	if failed, err := b.Plan(local.Data, Skip); !errors.Is(err, ErrReference) || failed.IDs != nil || failed.Skipped != nil {
		t.Fatal("exposed a plan with an unrelated jump", err)
	}
	base, err := b.Plan(Data{}, Skip)
	if err != nil || base.Summary.New != 2 || len(base.IDs) != 2 || len(base.Skipped) != 0 {
		t.Fatal("initial plan", err)
	}
	for _, policy := range []DuplicatePolicy{Skip, Rename, Overwrite} {
		plan, err := b.Plan(base.Data, policy)
		if err != nil || plan.Summary.Duplicate != 2 {
			t.Fatal(policy, err)
		}
		for _, id := range []string{"target", "jump"} {
			if plan.Skipped[id] != (policy == Skip) || (plan.IDs[id] == base.IDs[id]) != (policy != Rename) {
				t.Fatal("wrong duplicate disposition", policy)
			}
		}
		p, ok := plan.Data.Find(plan.IDs["target"])
		if !ok || !p.Favorite || p.JumpID != plan.IDs["jump"] || !slices.ContainsFunc(plan.Data.Mappings, func(r Mapping) bool {
			return r.ProfileID == p.ID && !r.OnConnect && !r.OnLaunch
		}) {
			t.Fatal("plan references disagree", policy)
		}
	}
}

func TestBackupPlanAmbiguousNames(t *testing.T) {
	p := BackupProfile{ID: "one", Name: "Same", Group: "A", User: "u", Host: "one.invalid", Port: 22}
	q := p
	q.ID, q.Group, q.Host = "two", "B", "two.invalid"
	b := Backup{Version: 1, Profiles: []BackupProfile{p, q}}
	flat, _, err := b.Subset(map[string]bool{"one": true, "two": true}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	local := Data{Version: 2, Profiles: []Profile{
		{ID: "one", Name: "Another", User: "u", Host: "one.invalid", Port: 22},
		{ID: "different", Name: "Same", Group: "A", User: "u", Host: "two.invalid", Port: 22},
	}}
	for _, policy := range []DuplicatePolicy{Skip, Overwrite} {
		if plan, err := b.Plan(local, policy); !errors.Is(err, ErrReference) || plan.IDs != nil {
			t.Fatal("ID and name conflict", policy, err)
		}
		if _, err := flat.Plan(Data{}, policy); !errors.Is(err, ErrReference) {
			t.Fatal("ambiguous flattened profiles", policy, err)
		}
	}
	plan, err := flat.Plan(Data{}, Rename)
	if err != nil || plan.Summary.Duplicate != 1 || plan.IDs["one"] == plan.IDs["two"] || plan.Data.Profiles[1].Name != "Same (2)" {
		t.Fatal("independent copies", err)
	}
}

func TestBackupReservedNamesAndLocalFolds(t *testing.T) {
	d := portableFixture(t)
	d.Profiles[0].Name = "A"
	d.Profiles[1].Name = "A"
	d.Profiles = append(d.Profiles, Profile{ID: "third", Name: "A (2)", User: "user", Host: "other.invalid", Port: 22})
	b := d.Backup(BackupParts{Profiles: true})
	selected := map[string]bool{"target": true, "jump": true, "third": true}
	b, _, err := b.Subset(selected, "Lab", true)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := b.Plan(Data{}, Rename)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := plan.Data.Find(plan.IDs["third"]); p.Name != "A (2)" {
		t.Fatal("displaced reserved name")
	}
	b.Profiles[1].Name = "B"
	plan, err = b.Plan(Data{Groups: []Group{{Path: "Lab", Folded: true}}}, Overwrite)
	if err != nil || !plan.Data.Groups[0].Folded {
		t.Fatal("reset local fold", err)
	}
}

func TestBackupWorkspacePreferences(t *testing.T) {
	source := portableFixture(t)
	local := portableFixture(t)
	local.Profiles[0].Binding = local.Binding(local.Profiles[0])
	local.Settings.EnterCopy, local.Settings.WorkspaceLayout, local.Settings.HistoryMiB = false, "Classic", 101
	local.Layout = Layout{SidebarHidden: true, SidebarWidth: 300}
	for _, tc := range []struct {
		name    string
		edit    func(*BackupSettings)
		copy    bool
		layout  string
		history int
	}{
		{"legacy", func(s *BackupSettings) { s.EnterCopy, s.WorkspaceLayout, s.HistoryMiB = nil, nil, nil }, false, "Classic", 101},
		{"partial", func(s *BackupSettings) { s.WorkspaceLayout = nil }, true, "Classic", 10},
		{"current", func(s *BackupSettings) {}, true, "Islands", 10},
		{"explicit", func(s *BackupSettings) { s.EnterCopy = new(false); s.HistoryMiB = new(500) }, false, "Islands", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := source.Backup(BackupParts{Profiles: true, Preferences: true})
			tc.edit(b.Preferences)
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			b, err = DecodeBackup(raw)
			if err != nil {
				t.Fatal(err)
			}
			part, _, err := b.Subset(map[string]bool{"target": true}, "", false)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := part.Plan(local, Skip)
			if err != nil {
				t.Fatal(err)
			}
			d := plan.Data
			if d.Settings.EnterCopy != tc.copy || d.Settings.WorkspaceLayout != tc.layout || d.Settings.HistoryMiB != tc.history || d.Layout != local.Layout || d.Profiles[0].CredentialRef != "SECRET-ID" || d.Profiles[0].ID != "target" {
				t.Fatal("incorrect settings or changed local identity")
			}
			part.Preferences = nil
			plan, err = part.Plan(local, Skip)
			if err != nil || !reflect.DeepEqual(plan.Data.Settings, local.Settings) {
				t.Fatal("connections changed preferences", err)
			}
		})
	}
}

func TestNullWorkspacePreferences(t *testing.T) {
	d := portableFixture(t)
	for _, name := range []string{"EnterCopy", "HistoryMiB", "WorkspaceLayout", "DoubleClickUpload"} {
		for _, backup := range []bool{false, true} {
			var value any = d
			section := "Settings"
			if backup {
				value = d.Backup(BackupParts{Preferences: true})
				section = "Preferences"
			}
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err = json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			doc[section].(map[string]any)[name] = nil
			raw, err = json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if backup {
				_, err = DecodeBackup(raw)
			} else {
				dir := t.TempDir()
				if err = os.WriteFile(filepath.Join(dir, "profiles.json"), raw, 0600); err != nil {
					t.Fatal(err)
				}
				var lock *os.File
				_, lock, err = Load(dir)
				if lock != nil {
					lock.Close()
				}
			}
			if err == nil {
				t.Error("accepted null", section, name)
			}
		}
	}
}

func TestDoubleClickPreferences(t *testing.T) {
	dir := t.TempDir()
	load := func() Data {
		t.Helper()
		d, f, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		return d
	}
	fresh := load()
	if !fresh.Settings.DoubleClickUpload || fresh.Settings.DoubleClickEdit {
		t.Fatal("new profile should transfer in both directions")
	}
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(`{"Version":2,"Settings":{"Zoom":100,"Points":12,"DoubleClickEdit":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	d := load()
	if d.Settings.DoubleClickUpload || !d.Settings.DoubleClickEdit {
		t.Fatal("legacy profile should open locally and retain remote edit")
	}
	for _, upload := range []bool{false, true} {
		for _, edit := range []bool{false, true} {
			d.Settings.DoubleClickUpload, d.Settings.DoubleClickEdit = upload, edit
			if err := d.Save(dir); err != nil {
				t.Fatal(err)
			}
			d = load()
			if d.Settings.DoubleClickUpload != upload || d.Settings.DoubleClickEdit != edit {
				t.Fatal("choice lost on restart")
			}
			b := d.Backup(BackupParts{Preferences: true})
			for _, legacy := range []bool{false, true} {
				if legacy {
					b.Preferences.DoubleClickUpload = nil
				}
				raw, err := json.Marshal(b)
				if err != nil {
					t.Fatal(err)
				}
				restored, err := DecodeBackup(raw)
				if err != nil {
					t.Fatal(err)
				}
				base := fresh
				base.Settings.DoubleClickUpload, base.Settings.DoubleClickEdit = legacy || !upload, !edit
				got, _, err := restored.Merge(base, Skip)
				if err != nil {
					t.Fatal(err)
				}
				if got.Settings.DoubleClickUpload != (upload && !legacy) || got.Settings.DoubleClickEdit != edit {
					t.Fatal("backup changed double click actions")
				}
			}
		}
	}
}
