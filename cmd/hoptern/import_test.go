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
		entry, err := z.Create("Xshell/研发/" + name + ".xsh")
		if err != nil {
			t.Fatal(err)
		}
		user := "test"
		fields := "UserKey=synthetic-key\r\nPassphrase=synthetic-phrase\r\nPassword=\r\n"
		if name == "bravo" {
			user = ""
			fields = "UserKey=\r\nPassphrase=\r\nPassword=synthetic-password\r\n"
		}
		session := "\ufeff[SessionInfo]\r\nVersion=8.1\r\n[CONNECTION]\r\nProtocol=SSH\r\nHost=" + name + ".invalid\r\nPort=2222\r\n" +
			"[CONNECTION:AUTHENTICATION]\r\nUserName=" + user + "\r\n" + fields + "[CONNECTION:PROXY]\r\nProxy=unresolved\r\n[CONNECTION:KEEPALIVE]\r\nKeepAliveInterval=45\r\nKeepAlive=1\r\n"
		if err := binary.Write(entry, binary.LittleEndian, utf16.Encode([]rune(session))); err != nil {
			t.Fatal(err)
		}
	}
	key, err := z.Create("Common/SECSH/UserKeys/synthetic-key.pri")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := key.Write([]byte("synthetic-body")); err != nil {
		t.Fatal(err)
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
	if !w.HasText("test@alpha.invalid:2222") || !w.HasText("bravo.invalid:2222") || w.HasText("Batch edit") || w.HasText("Supply users and jumps") || w.HasText("Xshell/Xshell") || !w.HasText("Xshell 8.1") {
		t.Fatalf("missing sessions, version rejected: %t", w.HasText("(version) × 2"))
	}
	if !w.HasText("Archived .pri files (1)") || !w.HasText("Matching .pri name") || !w.HasText("Passphrase present") || !w.HasText("Password present") || w.HasText("synthetic-") {
		t.Fatal("incorrect or unsafe authentication preview")
	}
	if !w.HasText("Direct, proxy or jump settings skipped") {
		t.Fatal("preview must disclose ignored Xshell routing")
	}
	for _, action := range []string{"Clear all", "Import", "Select all", "Import"} {
		if err := w.Click(action); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		if action == "Clear all" && a.writing {
			t.Fatal("selection triggered import")
		}
		if action == "Select all" && len(a.data.Profiles) != 0 {
			t.Fatal("empty selection was committed")
		}
	}
	wait(func() bool {
		return !a.writing && w.HasText("Imported 2 · Skipped 0 · Failed 0") && w.HasText("Setup needed for 2")
	})
	if err := w.Click("Done"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if a.modal.Peek() || !w.HasText("Setup needed") {
		t.Fatal("missing tree indicator after import")
	}
	a.open(a.data.Profiles[0], nil)
	w.Frame()
	if !w.Checked("Direct") || w.Checked("Jump host") || w.HasText("Choose Direct or Jump host") {
		t.Fatal("incomplete Xshell session should open with Direct selected")
	}
	if err := w.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	// The import callback queues a second snapshot. Drain it before
	// reading profiles.json so Windows cannot race its atomic replacement.
	if len(a.tabs) != 0 {
		t.Fatal("import opened a connection")
	}
	a.shutdown()
	<-a.shutdownDone
	if a.shutdownErr != nil {
		t.Fatal(a.shutdownErr)
	}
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
	if bytes.Contains(raw, []byte("synthetic-")) {
		t.Fatal("source authentication data persisted")
	}
	for _, p := range saved.Profiles {
		if p.AuthHint != map[string]string{"alpha": "key", "bravo": "password"}[p.Name] || p.KeyPath != "" {
			t.Fatal("expected only a method hint, without a key path")
		}
		if p.Group != "Xshell/研发" || p.Keepalive != 45 || p.Auth != "pending" || p.RoutePending || p.JumpID != "" || p.CredentialRef != "" || remote.Validate(destination(saved, p)) == nil {
			t.Fatal("unexpected session settings or credential")
		}
	}
}

func TestImportXshellUnresolvedKey(t *testing.T) {
	a, w := fixtureWindow(t)
	a.previewImport(fromXshell([]xshell.Record{{
		Profile:   profile.Profile{ID: "one", Name: "demo", Host: "demo.invalid", User: "test", Port: 22, Auth: "pending"},
		Evidence:  xshell.AuthEvidence{UserKey: true, KeyUnresolved: true},
		NeedsAuth: true,
	}}), nil)
	w.Frame()
	if !w.HasText("Duplicate or invalid key reference") || w.HasText("no .pri match") {
		t.Fatal("an ambiguous reference must not be reported as a missing key")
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

func TestImportXshellDrafts(t *testing.T) {
	rows := []xshell.Record{
		{Profile: profile.Profile{ID: "one", Name: "one", Host: "node.invalid", Port: 22, Auth: "agent"}, HasRouteSettings: true},
		{Profile: profile.Profile{ID: "two", Name: "two", Host: "key.invalid", User: "test", Port: 22, Auth: "key"}, NeedsAuth: true},
		{Problem: "protocol"},
	}
	v := newImportView(fromXshell(rows))
	b, err := v.snapshot().selection()
	if err != nil {
		t.Fatal(err)
	}
	base, f, err := profile.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	plan, err := b.Plan(base, profile.Skip)
	if err != nil || validateImport(plan.Data) != nil || len(plan.Data.Profiles) != 2 || len(v.request().auth) != 0 {
		t.Fatal("expected two importable drafts without secrets", err)
	}
	dir := t.TempDir()
	if err := plan.Data.Save(dir); err != nil {
		t.Fatal(err)
	}
	d, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	raw, err := json.Marshal(d.Backup(profile.BackupParts{Profiles: true}))
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := profile.DecodeBackup(raw)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := reloaded.Plan(base, profile.Skip)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []profile.Data{plan.Data, d, restored.Data} {
		p, q := data.Profiles[0], data.Profiles[1]
		if p.User != "" || p.RoutePending || p.JumpID != "" || p.AuthHint != "agent" || q.AuthHint != "key" ||
			remote.Validate(destination(data, p)) == nil || remote.Validate(destination(data, q)) == nil {
			t.Fatal("lost setup state or draft can connect")
		}
	}
	for _, mode := range []profile.DuplicatePolicy{profile.Skip, profile.Rename, profile.Overwrite} {
		merged, err := b.Plan(d, mode)
		if err != nil || merged.Summary.Duplicate != 2 {
			t.Fatal("cannot resolve duplicates", err)
		}
		for _, p := range merged.Data.Profiles {
			if remote.Validate(destination(merged.Data, p)) == nil {
				t.Fatal("duplicate policy allowed a draft to connect")
			}
		}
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
	if err := os.WriteFile(file, []byte("[Session_Info]\nVersion=8.0\n[Connection]\nProtocol=SSH\nHost=example.invalid\nUserName=user\nAuthMethod=password\nJumpHost=unmapped\n"), 0600); err != nil {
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
	wait(func() bool { return !a.writing && w.HasText("Imported 1 · Skipped 0") })
	if len(a.data.Profiles) != 1 || a.data.Profiles[0].Group != "Xshell" || len(a.tabs) != 0 {
		t.Fatal("unexpected drop result")
	}
	if p := a.data.Profiles[0]; p.Auth != "pending" || p.AuthHint != "password" || p.RoutePending || p.JumpID != "" {
		t.Fatal("only the password should require setup, with Direct preselected")
	}
}

func TestImportXshellOverwriteRoute(t *testing.T) {
	a, w := fixtureWindow(t)
	jump := profile.Profile{ID: "edge", Name: "Edge", Host: "edge.invalid", User: "test", Port: 22, Auth: "agent"}
	saved := profile.Profile{ID: "local", Group: "Xshell", Name: "node", Host: "node.invalid", User: "test", Port: 22, Auth: "agent", JumpID: jump.ID}
	a.data = a.data.With(jump, false).With(saved, false)
	incoming := saved
	incoming.ID, incoming.Group, incoming.JumpID = "incoming", "", ""
	src := fromXshell([]xshell.Record{{Profile: incoming}})
	b, err := newImportView(src).snapshot().selection()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []profile.DuplicatePolicy{profile.Skip, profile.Rename, profile.Overwrite} {
		plan, err := b.Plan(a.data, mode)
		if err != nil {
			t.Fatal(err)
		}
		p, ok := plan.Data.Find(saved.ID)
		if !ok || mode != profile.Overwrite && p.JumpID != jump.ID {
			t.Fatal("lost the existing route without overwriting")
		}
		p, ok = plan.Data.Find(plan.IDs[incoming.ID])
		if !ok || mode != profile.Skip && (p.JumpID != "" || p.RoutePending) {
			t.Fatal("imported session did not default to Direct")
		}
	}
	a.previewImport(src, nil)
	w.Frame()
	for _, label := range []string{"Skip", "Overwrite", "Import"} {
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	p, _ := a.data.Find(saved.ID)
	if !w.HasText("switch to Direct, removing saved jump settings") || !w.HasText("Confirm the options above first") || a.writing || p.JumpID != jump.ID {
		t.Fatal("switching a saved route to Direct requires explicit confirmation")
	}
}

func TestImportExplicitRoute(t *testing.T) {
	a, w := fixtureWindow(t)
	p := profile.Profile{ID: "draft", Name: "draft", Host: "draft.invalid", User: "test", Port: 22, Auth: "pending", RoutePending: true, AuthHint: "password"}
	j := profile.Profile{ID: "edge", Name: "Edge", Host: "edge.invalid", Port: 22, User: "test", Auth: "agent"}
	a.data = a.data.With(p, false).With(j, false)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	a.openFiles(p)
	w.Frame()
	if !w.HasText("Finish SSH setup") || len(a.tabs) != 0 {
		t.Fatal("file manager bypassed setup")
	}
	click("Cancel")
	a.open(p, nil)
	w.Frame()
	if !w.HasText("Finish SSH setup") || w.Checked("Direct") || w.Checked("Jump host") || len(a.tabs) != 0 {
		t.Fatal("unconfirmed route or SSH tab opened")
	}
	click("Save & connect")
	if !w.HasText("Choose Direct or Jump host") || len(a.tabs) != 0 {
		t.Fatal("accepted unresolved route")
	}
	click("Jump host")
	if w.HasText("Choose Direct or Jump host") || !w.HasText("Choose a saved jump host") {
		t.Fatal("warning should move to the missing jump profile")
	}
	click("Select jump host")
	click(j.Name + " · " + endpoint(j))
	if w.HasText("Choose a saved jump host") {
		t.Fatal("jump warning persisted after selection")
	}
	click("Save")
	got, _ := a.saved(p.ID)
	if got.JumpID != j.ID || got.Auth != "password" || got.RoutePending || got.AuthHint != "" || len(a.tabs) != 0 {
		t.Fatal("explicit jump was not saved")
	}
}

func TestImportFinishSetup(t *testing.T) {
	a, w := fixtureWindow(t)
	p := profile.Profile{ID: "one", Name: "one", Host: "one.invalid", Port: 22, Auth: "pending", RoutePending: true}
	a.data = a.data.With(p, false)
	a.open(p, nil)
	w.Frame()
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	if !w.HasText("Enter a username") || !w.HasText("Choose Direct or Jump host") || !w.HasText("Choose an authentication method") {
		t.Fatal("all missing fields should be marked before submission")
	}
	click("Advanced")
	click("Save")
	if !w.HasText("Enter a username") || !a.modal.Peek() {
		t.Fatal("submit did not return to the incomplete basic fields")
	}
	label, ok := w.Find("Username")
	if !ok {
		t.Fatal("missing user field")
	}
	w.ClickAt(ui.Point{X: label.X + label.W + 40, Y: label.Center().Y})
	w.Type("tester")
	w.Frame()
	if w.HasText("Enter a username") || !w.HasText("Choose Direct or Jump host") {
		t.Fatal("filling the username should clear only its warning")
	}
	click("Direct")
	click("Save")
	if !w.HasText("Choose an authentication method") || w.HasText("Choose Direct or Jump host") {
		t.Fatal("authentication was inferred")
	}
	click("Pending")
	click("Password")
	if w.HasText("Choose an authentication method") || w.HasText("Enter a value to save") {
		t.Fatal("optional password incorrectly required")
	}
	click("Remember password on save")
	if !w.HasText("Enter a value to save") {
		t.Fatal("missing saved password not marked")
	}
	click("Remember password on save")
	if w.HasText("Enter a value to save") {
		t.Fatal("password warning persisted after clearing Remember")
	}
	click("Save")
	got, _ := a.saved(p.ID)
	if got.User != "tester" || got.JumpID != "" || got.Auth != "password" || got.RoutePending || len(a.tabs) != 0 || remote.Validate(destination(a.data, got)) != nil {
		t.Fatal("explicit direct route was not saved")
	}
}

func TestImportSetupKeyHint(t *testing.T) {
	a, w := fixtureWindow(t)
	a.language.Set("zh")
	p := profile.Profile{ID: "key", Name: "one", User: "test", Host: "one.invalid", Port: 22, Auth: "pending", AuthHint: "key"}
	a.data = a.data.With(p, false)
	a.open(p, nil)
	w.Frame()
	if !w.HasText("请选择本机私钥") || w.HasText("请填写用户名") || w.HasText("请输入要保存的值") {
		t.Fatal("only the key path is required")
	}
	label, ok := w.Find("私钥路径")
	if !ok {
		t.Fatal("missing key path input")
	}
	w.ClickAt(ui.Point{X: label.X + label.W + 40, Y: label.Center().Y})
	w.Type("  ")
	w.Frame()
	if !w.HasText("请选择本机私钥") {
		t.Fatal("whitespace cleared the warning")
	}
	w.Type(filepath.Join(t.TempDir(), "example"))
	w.Frame()
	if w.HasText("请选择本机私钥") {
		t.Fatal("key path warning persisted")
	}
	w.Key(ui.Ctrl, ui.KeyA)
	w.Key(0, ui.KeyBackspace)
	w.Frame()
	if !w.HasText("请选择本机私钥") {
		t.Fatal("clearing the path did not restore its warning")
	}
}

func TestImportSetupReveal(t *testing.T) {
	a, w := fixtureWindow(t)
	w.Resize(720, 410)
	w.Frame()
	p := profile.Profile{ID: "draft", Name: "one", User: "test", Host: "one.invalid", Port: 22, Auth: "pending", AuthHint: "key"}
	a.data = a.data.With(p, false)
	a.open(p, nil)
	w.Frame()
	for _, action := range []string{"Advanced", "Save"} {
		if err := w.Click(action); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	w.Frame()
	// The incomplete key control must be reachable without manually scrolling.
	key, ok := w.Find("Key path")
	save, saved := w.Find("Save")
	basic, tab := w.Find("Basic")
	if !ok || !saved || !tab || key.Center().Y <= basic.Center().Y || key.Center().Y >= save.Center().Y {
		t.Fatal("missing control was not revealed in the basic pane")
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
	if a.keySources == "" || a.listeners == "" {
		t.Fatal("missing consent for new key or public listener")
	}
}
