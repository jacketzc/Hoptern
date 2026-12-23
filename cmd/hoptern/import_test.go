package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/xshell"
)

func TestImportSourcePicker(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	entry, err := z.Create("Sessions/研发/测试.xsh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("[Session_Info]\nVersion=8.0\n[Connection]\nProtocol=SSH\nHost=example.invalid\nUserName=user\nAuthMethod=password\n")); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "会话导出.xts")
	if err := os.WriteFile(file, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		lang, label string
		ext         []string
		dir, multi  bool
	}{
		{"zh", "选择 Xshell 文件（.xts、.xsh）…", []string{"xts", "xsh"}, false, true},
		{"en", "Choose Xshell files (.xts, .xsh)…", []string{"xts", "xsh"}, false, true},
		{"zh", "选择 Xshell 会话目录…", nil, true, false},
		{"en", "Choose a Hoptern backup (.hoptern, .json)…", []string{"hoptern", "json"}, false, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			a, w := fixtureWindow(t)
			a.language.Set(tc.lang)
			picked := make(chan mygo.OpenDialogOptions, 1)
			a.chooseImportSource(func(o mygo.OpenDialogOptions) ([]string, error) {
				picked <- o
				if tc.multi {
					return []string{file}, nil
				}
				return nil, nil
			})
			w.Frame()
			if err := w.Click(tc.label); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			select {
			case opts := <-picked:
				if opts.Directory != tc.dir || opts.Multiple != tc.multi ||
					(tc.dir && len(opts.Filters) != 0) ||
					(!tc.dir && (len(opts.Filters) != 1 || !slices.Equal(opts.Filters[0].Extensions, tc.ext))) {
					t.Fatalf("wrong picker options: %+v", opts)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("picker did not open")
			}
			if !tc.multi {
				return
			}
			for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && !w.HasText("user@example.invalid"); time.Sleep(5 * time.Millisecond) {
				w.Frame()
			}
			if !w.HasText("user@example.invalid") || !w.HasText("Xshell/研发") || !a.modal.Peek() || len(a.data.Profiles) != 0 || len(a.tabs) != 0 {
				t.Fatal("expected an Xshell preview without writing or connecting")
			}
		})
	}
}

func TestImportXshell81(t *testing.T) {
	a, w := fixtureWindow(t)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range []string{"alpha", "bravo"} {
		entry, err := z.Create("Sessions/研发/" + name + ".xsh")
		if err != nil {
			t.Fatal(err)
		}
		session := "\ufeff[SessionInfo]\r\nVersion=8.1\r\n[CONNECTION]\r\nProtocol=SSH\r\nHost=" + name + ".invalid\r\nPort=2222\r\n" +
			"[CONNECTION:AUTHENTICATION]\r\nUserName=test\r\n[CONNECTION:KEEPALIVE]\r\nKeepAliveInterval=45\r\nKeepAlive=1\r\n"
		if err := binary.Write(entry, binary.LittleEndian, utf16.Encode([]rune(session))); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "export.xts")
	if err := os.WriteFile(file, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	a.importFiles([]string{file})
	wait := func(done func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			w.Frame()
			if done() {
				return
			}
		}
		t.Fatal("import timed out")
	}
	wait(func() bool { return a.modal.Peek() })
	w.Frame()
	if !w.HasText("test@alpha.invalid:2222") || !w.HasText("test@bravo.invalid:2222") || !w.HasText("Xshell 8.1") {
		t.Fatalf("missing sessions, version rejected: %t", w.HasText("(version) × 2"))
	}
	if err := w.Click("Import"); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return !a.writing && w.HasText("Profiles saved 2 (pending 2)") })
	raw, err := os.ReadFile(filepath.Join(a.dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved profile.Data
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Profiles) != 2 || len(a.data.Profiles) != 2 || len(a.tabs) != 0 {
		t.Fatal("expected two saved sessions and no connections")
	}
	for _, p := range saved.Profiles {
		if p.Group != "Xshell/研发" || p.Keepalive != 45 || p.Auth != "pending" || p.CredentialRef != "" {
			t.Fatal("unexpected session settings or credential")
		}
	}
}

func TestImportXshellAllRejected(t *testing.T) {
	a, w := fixtureWindow(t)
	a.previewImport(fromXshell([]xshell.Record{{Problem: "version"}, {Problem: "version"}}), nil)
	w.Frame()
	if !w.HasText("(version) × 2") || !w.HasText("No importable SSH sessions") ||
		w.HasExactText("Import") || w.HasText("Batch edit") || w.HasText("Supply users and jumps") {
		t.Fatal("empty preview should show the reasons without offering import")
	}
}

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

func TestImportBatchUI(t *testing.T) {
	a, w := fixtureWindow(t)
	src := fromXshell([]xshell.Record{{Version: "8", Profile: profile.Profile{ID: "x", Group: "g", Name: "test", Auth: "agent", Host: "example.invalid", Port: 22}}})
	a.previewImport(src, nil)
	w.Frame()
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	click("Import")
	if a.writing || len(a.data.Profiles) > 0 || !a.modal.Peek() {
		t.Fatal("accepted missing user")
	}
	click("Batch edit")
	label, ok := w.Find("User")
	if !ok {
		t.Fatal("missing user field")
	}
	w.ClickAt(ui.Point{X: label.X + label.W + 40, Y: label.Center().Y})
	w.Type("tester")
	click("Select all")
	click("Apply to checked rows below")
	click("Merge preview")
	if !w.HasText("tester@example.invalid") {
		t.Fatal("preview did not show the updated account")
	}
	click("Cancel")
	if a.modal.Peek() || len(a.data.Profiles) > 0 {
		t.Fatal("cancel published batch edits")
	}
}

func TestImportEncryptedPreview(t *testing.T) {
	a, w := fixtureWindow(t)
	b := importFixture().Backup(profile.BackupParts{Profiles: true})
	pass := "test-only-phrase"
	raw, err := archive.Encode(archive.Payload{Backup: b}, pass)
	if err != nil {
		t.Fatal(err)
	}
	a.unlockBackup(raw)
	w.Frame()
	label, ok := w.Find("Password")
	if !ok {
		t.Fatal("missing password field")
	}
	w.ClickAt(ui.Point{X: label.X + label.W + 40, Y: label.Center().Y})
	w.Type(pass)
	if err := w.Click("Unlock"); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(30 * time.Second); time.Now().Before(until); time.Sleep(15 * time.Millisecond) {
		w.Frame()
		if w.HasText("Merge preview") {
			if len(a.data.Profiles) != 0 {
				t.Fatal("decryption committed without consent")
			}
			if err := w.Click("Cancel"); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			if a.modal.Peek() || len(a.data.Profiles) != 0 {
				t.Fatal("cancel failed")
			}
			return
		}
	}
	t.Fatal("did not reach preview")
}

func TestImportJumpBatchInvalidation(t *testing.T) {
	for _, resupply := range []bool{false, true} {
		v := newImportView(fromXshell([]xshell.Record{
			{Profile: profile.Profile{ID: "jump", User: "old", Auth: "password"}},
			{Profile: profile.Profile{ID: "target", User: "new", Auth: "password"}},
		}))
		v.src.Backup.Profiles[1].JumpID = "jump"
		v.src.Auth["target"] = archive.Secret{Password: "previous"}
		v.batch["jump"].Set(true)
		v.batch["target"].Set(true)
		v.user.Set("new")
		if resupply {
			v.method.Set("password")
			v.secret.Set("replacement")
		}
		if err := v.editBatch(); err != nil {
			t.Fatal(err)
		}
		got := v.src.Auth["target"].Password
		if resupply && got != "replacement" || !resupply && got != "" {
			t.Fatal("stale jump credential")
		}
	}
}

func TestImportEffectiveApprovals(t *testing.T) {
	d := importFixture()
	d.Mappings[0].ListenIP = "0.0.0.0"
	plan := profile.ImportPlan{Data: d, IDs: map[string]string{"source": "fixture"}}
	r := importCredentials{auth: map[string]archive.Secret{"source": {KeyID: "key"}}, keys: map[string][]byte{"key": {1}}}
	_, keys := r.resolve(plan, d)
	if approvals(plan, d, keys) != (importApprovals{}) {
		t.Fatal("unchanged mapping or excluded key needs approval")
	}
	_, keys = r.resolve(plan, profile.Data{})
	a := approvals(plan, profile.Data{}, keys)
	if !a.keys || a.listeners == "" {
		t.Fatal("missing consent for new key or public listener")
	}
}
