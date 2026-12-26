package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

const tabbyFixture = `groups:
  - {id: child, name: 开发, parent: root}
  - {id: root, name: Lab}
profiles:
  - type: ssh
    name: direct
    group: child
    options: {host: 127.0.0.1, user: tester, auth: password, password: discard-me}
  - type: ssh
    name: via
    options:
      host: 127.0.0.1
      user: tester
      port: 2022
      auth: agent
      jumpHost: discard-me
      scripts: [discard-me]
      forwardedPorts: [discard-me]
  - type: local
  - type: ssh
    options: {port: 22}
  - type: ssh
    options: {host: 127.0.0.1, port: -1}
ssh:
  knownHosts: [discard-me]
`

func tabbyFile(t *testing.T, body string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "合成.YML")
	if err := os.WriteFile(name, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func awaitTabby(t *testing.T, w *ui.Tester, label string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		w.Frame()
		if w.HasText(label) {
			return
		}
	}
	t.Fatalf("expected %q", label)
}

func clickTabby(t *testing.T, w *ui.Tester, label string) {
	t.Helper()
	if err := w.Click(label); err != nil {
		t.Fatal(err)
	}
	w.Frame()
}

func TestImportTabbySourcesAndCancel(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	if err := os.Mkdir(filepath.Join(root, "tabby"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "tabby", "config.yaml")
	if err := os.WriteFile(path, []byte(tabbyFixture), 0600); err != nil {
		t.Fatal(err)
	}
	a, w := fixtureWindow(t)
	a.language.Set("zh")
	a.chooseImportSource(func(mygo.OpenDialogOptions) ([]string, error) {
		t.Error("unexpected native picker")
		return nil, nil
	})
	w.Frame()
	clickTabby(t, w, "打开本机 Tabby 配置")
	awaitTabby(t, w, "Tabby 会话")
	if !w.HasText("须复核路由") || !w.HasText("Tabby/Lab/开发/direct") || w.HasText("discard-me") {
		t.Fatal("missing route warning, hierarchy or unsafe preview")
	}
	clickTabby(t, w, "取消")
	a.language.Set("en")
	a.chooseImportSource(func(o mygo.OpenDialogOptions) ([]string, error) {
		if o.Multiple || o.Directory || len(o.Filters) != 1 || !slices.Equal(o.Filters[0].Extensions, []string{"yaml", "yml"}) {
			t.Error("incorrect YAML filter")
		}
		return []string{path}, nil
	})
	w.Frame()
	clickTabby(t, w, "Choose Tabby configuration (.yaml, .yml)…")
	awaitTabby(t, w, "Tabby sessions")
	clickTabby(t, w, "Clear all")
	clickTabby(t, w, "Import")
	if !w.HasText("Select at least one Tabby session") || a.writing {
		t.Fatal("empty selection submitted")
	}
	clickTabby(t, w, "Cancel")
	if a.modal.Peek() || len(a.data.Profiles)+len(a.data.Groups)+len(a.tabs) != 0 || a.writing {
		t.Fatal("cancel changed configuration or workspace")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != tabbyFixture {
		t.Fatal("source changed")
	}
}

func TestImportTabbyNativeGroups(t *testing.T) {
	path := tabbyFile(t, `groups:
  - id: a
    name: Alpha
    defaults:
      ssh:
        options:
          jumpHost: synthetic-jump
  - {id: b, name: Beta}
  - {id: dev-a, name: Dev, parentGroupId: a}
  - {id: dev-b, name: Dev, parentGroupId: b}
profiles:
  - {id: one, type: ssh, name: api, group: dev-a, options: {host: a.example.invalid, user: demo, auth: password}}
  - {id: two, type: ssh, name: api, group: dev-b, options: {host: b.example.invalid, user: demo, auth: password}}
`)
	a, w := fixtureWindow(t)
	a.importFiles([]string{path})
	awaitTabby(t, w, "Selected 2 of 2")
	if !w.HasText("Tabby/Alpha/Dev/api") || !w.HasText("Tabby/Beta/Dev/api") ||
		!w.HasText("Duplicates 0") || !w.HasText("route review required") || w.HasText("synthetic-jump") {
		t.Error("preview lost distinct group paths or mishandled the inherited route")
	}
	clickTabby(t, w, "Cancel")
	if a.modal.Peek() || a.writing || len(a.data.Profiles)+len(a.data.Groups)+len(a.tabs) != 0 {
		t.Fatal("cancel changed configuration or workspace")
	}

	a.importFiles([]string{path})
	awaitTabby(t, w, "Selected 2 of 2")
	clickTabby(t, w, "Import")
	awaitTabby(t, w, "Imported ")
	if !w.HasText("Imported 2 · Skipped 0 · Failed 0") || len(a.data.Profiles) != 2 {
		t.Fatalf("default Skip imported %d of 2, want both with zero skips or failures", len(a.data.Profiles))
	}
	clickTabby(t, w, "Done")
	via, direct := a.data.Profiles[0], a.data.Profiles[1]
	if via.Name != "api" || via.Group != "Tabby/Alpha/Dev" || via.Host != "a.example.invalid" ||
		!via.RoutePending || via.Auth != "pending" || via.AuthHint != "password" || via.JumpID != "" ||
		direct.Name != "api" || direct.Group != "Tabby/Beta/Dev" || direct.Host != "b.example.invalid" ||
		direct.RoutePending || direct.Auth != "password" || direct.JumpID != "" || via.ID == direct.ID {
		t.Fatal("import lost the group paths, identities or independent route states")
	}
	a.open(via, nil)
	w.Frame()
	if !w.HasText("Choose Direct or Jump host") || w.Checked("Direct") || w.Checked("Jump host") || len(a.tabs) != 0 {
		t.Fatal("first open bypassed inherited route review")
	}
}

func TestImportTabbyTreeDropAndReview(t *testing.T) {
	a, w := fixtureWindow(t)
	a.data = a.data.AddGroup("Drop here")
	bump(a.treeRev)
	w.Frame()
	r, ok := w.Find("Drop here")
	if !ok || !w.DropFiles(r.Center(), tabbyFile(t, tabbyFixture)) {
		t.Fatal("Connections did not accept YAML")
	}
	awaitTabby(t, w, "route review required")
	if !w.HasText("Skipped non-SSH") || !w.HasText("Invalid port") || !w.HasText("Invalid address") ||
		w.HasText("discard-me") || len(a.data.Profiles) != 0 {
		t.Fatal("incorrect preview")
	}
	clickTabby(t, w, "Import")
	awaitTabby(t, w, "Imported 2 · Skipped 1 · Failed 2")
	if !w.HasText("Setup needed for 1") || !w.HasText("Invalid port") {
		t.Fatal("incomplete result summary")
	}
	clickTabby(t, w, "Done")
	if len(a.tabs) != 0 || len(a.data.Profiles) != 2 || len(a.data.Mappings) != 0 {
		t.Fatal("unexpected import side effects")
	}
	p, via := a.data.Profiles[0], a.data.Profiles[1]
	if p.Group != "Tabby/Lab/开发" || p.Port != 22 || p.Auth != "password" || p.RoutePending || p.CredentialRef != "" ||
		via.AuthHint != "agent" || !via.RoutePending || via.JumpID != "" || remote.Validate(destination(a.data, via)) == nil {
		t.Fatal("incorrect route or identity")
	}
	a.open(via, nil)
	w.Frame()
	if w.Checked("Direct") || w.Checked("Jump host") || !w.HasText("Choose Direct or Jump host") {
		t.Fatal("route review bypassed")
	}
	clickTabby(t, w, "Save")
	if !a.modal.Peek() || len(a.tabs) != 0 {
		t.Fatal("unconfirmed route submitted")
	}
	clickTabby(t, w, "Direct")
	clickTabby(t, w, "Save")
	if got, ok := a.saved(via.ID); !ok || got.RoutePending || got.Auth != "agent" || got.JumpID != "" {
		t.Fatal("explicit Direct not applied")
	}
	a.shutdown()
	<-a.shutdownDone
	raw, err := os.ReadFile(filepath.Join(a.dir, "profiles.json"))
	if a.shutdownErr != nil || err != nil || bytes.Contains(raw, []byte("discard-me")) {
		t.Fatal("invalid or unsafe persisted configuration")
	}
}

func TestImportTabbyInvalidFiles(t *testing.T) {
	a, w := fixtureWindow(t)
	for _, tc := range []struct{ body, message string }{
		{"", "configuration is empty"},
		{tabbyFixture + "broken: [discard-me", "Invalid or unsupported Tabby YAML"},
		{"encrypted: true\ndata: discard-me", "Encrypted Tabby configurations"},
	} {
		a.importFiles([]string{tabbyFile(t, tc.body)})
		awaitTabby(t, w, tc.message)
		if !a.modal.Peek() || a.notice.Peek().text != "" || a.writing || len(a.data.Profiles)+len(a.data.Groups)+len(a.tabs) != 0 || w.HasText("discard-me") {
			t.Fatal("broken file escaped the chooser, produced a partial import or exposed input")
		}
		clickTabby(t, w, "Cancel")
	}
	a.importFiles([]string{tabbyFile(t, "profiles: [{type: local}, {type: ssh}]")})
	awaitTabby(t, w, "Imported 0 · Skipped 1 · Failed 1")
	if w.HasExactText("Import") || !w.HasText("No importable SSH sessions") {
		t.Fatal("all-rejected preview offered a write")
	}
}

func TestImportTabbyRepeatedInvalidDrop(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	if err := os.Mkdir(filepath.Join(root, "tabby"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tabby", "config.yaml"), []byte(tabbyFixture), 0600); err != nil {
		t.Fatal(err)
	}
	a, w := jumpEditor(t)
	path := tabbyFile(t, "profiles: [")
	const problem = "Invalid or unsupported Tabby YAML"
	dropTwice := func() {
		t.Helper()
		for range 2 {
			a.importFiles([]string{path})
		}
		// Deliver both read results before interacting with the chooser.
		a.jobs.Wait()
		awaitTabby(t, w, problem)
		if len(a.dialogs) != 1 || a.notice.Peek().text != "" || !w.HasText("Choose configuration file…") {
			t.Fatalf("expected one inline error, got %d dialogs", len(a.dialogs))
		}
	}
	dropTwice()
	clickTabby(t, w, "Cancel")
	w.Frame()
	if a.modal.Peek() || len(a.dialogs) != 0 || w.HasText(problem) {
		t.Fatal("one cancellation did not dismiss the failed drops")
	}

	dropTwice()
	owner := a.dialogs[0]
	const local = "Open local Tabby configuration"
	if err := w.Focus(local); err != nil {
		t.Fatal(err)
	}
	// Another failure arriving after focus moved must reuse the mounted chooser.
	a.importFiles([]string{tabbyFile(t, "")})
	a.jobs.Wait()
	w.Frame()
	if len(a.dialogs) != 1 || a.dialogs[0] != owner || !w.Focused(local) || !w.HasText("configuration is empty") || w.HasText(problem) {
		t.Fatal("late drop failed to update the focused chooser in place")
	}
	w.Key(0, ui.KeyEnter)
	awaitTabby(t, w, "Tabby sessions")
	if len(a.dialogs) != 1 || w.HasText("configuration is empty") || a.writing || len(a.data.Profiles) != 0 {
		t.Fatal("retry did not produce a single clean preview")
	}
	a.jobs.Wait()
}

func TestImportTabbyLateDrop(t *testing.T) {
	invalid := tabbyFile(t, "profiles: [")
	valid := tabbyFile(t, tabbyFixture)
	const problem = "Invalid or unsupported Tabby YAML"

	t.Run("cancel and reopen", func(t *testing.T) {
		a, w := jumpEditor(t)
		// Queue both reads before the frame, with cancellation and reopening
		// between their UI callbacks. Neither read sees the new chooser.
		a.importFiles([]string{invalid})
		a.jobs.Wait()
		a.post(a.cancelForm)
		a.post(func() { a.chooseImportSource(nil) })
		a.importFiles([]string{invalid})
		a.jobs.Wait()
		w.Frame()
		if len(a.dialogs) != 1 || !w.HasText("Choose Tabby configuration") || w.HasText(problem) || a.notice.Peek().text != "" {
			t.Fatal("late drop contaminated the reopened chooser")
		}
	})

	t.Run("successful selection", func(t *testing.T) {
		a, w := jumpEditor(t)
		release := make(chan struct{})
		a.chooseImportSource(func(mygo.OpenDialogOptions) ([]string, error) {
			<-release
			return []string{valid}, nil
		})
		w.Frame()
		clickTabby(t, w, "Choose Tabby configuration (.yaml, .yml)…")
		// Post the picker success first, but start the drop before the UI
		// processes that success and closes the chooser.
		close(release)
		a.jobs.Wait()
		a.importFiles([]string{invalid})
		a.jobs.Wait()
		awaitTabby(t, w, "Tabby sessions")
		a.jobs.Wait()
		if len(a.dialogs) != 1 || w.HasText(problem) || a.notice.Peek().text != "" {
			t.Fatal("late drop queued an error behind the successful preview")
		}
	})

	t.Run("valid drop survives cancellation", func(t *testing.T) {
		a, w := jumpEditor(t)
		a.importFiles([]string{invalid})
		a.jobs.Wait()
		a.post(a.cancelForm)
		a.importFiles([]string{valid})
		a.jobs.Wait()
		awaitTabby(t, w, "Tabby sessions")
		a.jobs.Wait()
		if len(a.dialogs) != 1 || w.HasText(problem) || a.writing {
			t.Fatal("expected an independent valid preview")
		}
	})
}

func TestImportTabbyChooseLocalKey(t *testing.T) {
	src, err := readTabby(tabbyFile(t, "profiles:\n  - type: ssh\n    options: {host: 127.0.0.1, user: tester, auth: publicKey, privateKeys: [/foreign/one, /foreign/two]}"))
	if err != nil {
		t.Fatal(err)
	}
	one, two := localImportKey(t, "one", false), localImportKey(t, "two", true)
	a, w := fixtureWindow(t)
	a.previewWithPicker(src, nil, func(opts mygo.OpenDialogOptions) ([]string, error) {
		if !opts.Multiple || opts.Directory {
			t.Error("expected local key multi-select")
		}
		return []string{one, two}, nil
	})
	w.Frame()
	clickTabby(t, w, "Choose OpenSSH keys…")
	awaitTabby(t, w, "Keys linked for 0 of 1")
	if !w.HasText("2 source candidates") || w.HasText("/foreign/") || w.HasText("Xshell") {
		t.Fatal("key candidates were not isolated")
	}
	if r, ok := w.Find("Select all"); ok {
		w.Scroll(r.Center(), 0, 360)
		w.Frame()
	}
	clickTabby(t, w, "Choose on first open")
	clickTabby(t, w, "two")
	awaitTabby(t, w, "Keys linked for 1 of 1")
	clickTabby(t, w, "Import")
	awaitTabby(t, w, "Imported 1 · Skipped 0 · Failed 0")
	if len(a.data.Profiles) != 1 || a.data.Profiles[0].KeyPath != two || a.data.Profiles[0].AuthHint != "key" {
		t.Fatal("wrong key persisted")
	}
}

func TestImportTabbyLocalKeysAndDrafts(t *testing.T) {
	src, err := readTabby(tabbyFile(t, `profiles:
  - type: ssh
    name: key
    options:
      host: 127.0.0.1
      user: tester
      auth: publicKey
      privateKeys: [/foreign/one, /foreign/two]
      passphrase: discard-me
  - {type: ssh, name: missing, options: {host: 127.0.0.1}}
  - {type: ssh, name: interactive, options: {host: 127.0.0.1, auth: keyboardInteractive}}
  - {type: ssh, name: proxy, options: {host: 127.0.0.1, user: tester, auth: password, proxyCommand: discard-me}}
`))
	if err != nil || len(src.Backup.Profiles) != 4 || len(missingPaths(src.Backup)) != 0 || len(src.Auth)+len(src.Keys) != 0 {
		t.Fatal("invalid projection")
	}
	rows := src.Backup.Profiles
	if rows[0].KeyPath != "" || src.tabby.keyCounts[rows[0].ID] != 2 || rows[1].AuthHint != "" ||
		rows[2].AuthHint != "interactive" || !rows[3].RoutePending || rows[3].AuthHint != "password" {
		t.Fatal("incorrect pending setup")
	}
	one, two := localImportKey(t, "one", false), localImportKey(t, "two", true)
	keys, failed := readXshellKeys([]string{one, two})
	if keys == nil || failed != 0 {
		t.Fatal("failed to validate synthetic local keys")
	}
	keys.match(src)
	choice := keys.byID[rows[0].ID]
	if choice == nil || choice.Peek() != "" || len(keys.byID) != 1 {
		t.Fatal("unexpected automatic key selection")
	}
	v := newImportView(src)
	v.localKeys.Set(keys)
	choice.Set(one)
	choice.Set(two)
	b, err := v.snapshot().selection()
	if err != nil || b.Profiles[0].KeyPath != two || rows[0].KeyPath != "" {
		t.Fatal("relink did not select exactly one local path")
	}
	req := v.request()
	plan, err := req.plan(b, profile.Data{Version: 2}, profile.Skip)
	if err != nil || !req.localKeysUnchanged(b, plan) {
		t.Fatal("confirmed link rejected")
	}
	for _, p := range plan.Data.Profiles {
		if p.Auth != "pending" || remote.Validate(destination(plan.Data, p)) == nil {
			t.Fatal("draft can connect")
		}
	}
	if err := os.Remove(two); err != nil || req.localKeysUnchanged(b, plan) {
		t.Fatal("missing local key accepted")
	}
}

func TestImportTabbyDuplicatesAndBinding(t *testing.T) {
	src, err := readTabby(tabbyFile(t, `profiles:
  - {type: ssh, id: unrelated, name: same, options: {host: 127.0.0.1, user: tester, auth: password}}
  - {type: ssh, name: same, options: {host: 127.0.0.1, user: other, auth: agent}}
`))
	if err != nil {
		t.Fatal(err)
	}
	v := newImportView(src)
	req := v.request()
	b, err := v.snapshot().selection()
	if err != nil || len(b.Profiles) != 2 {
		t.Fatal("missing input profiles")
	}
	p := profile.Profile{ID: "local", Name: "same", Group: "Tabby", Host: "127.0.0.1", Port: 22, User: "tester", Auth: "password", CredentialRef: "fixture"}
	base := profile.Data{Version: 2}
	p.Binding = base.Binding(p)
	base = base.With(p, false)
	skip, err := req.plan(b, base, profile.Skip)
	if err != nil || len(skip.Skipped) != 2 || len(skip.Data.Profiles) != 1 || skip.Data.Profiles[0] != p {
		t.Fatal("default skip changed the existing profile")
	}
	rename, err := req.plan(b, base, profile.Rename)
	if err != nil || len(rename.Data.Profiles) != 3 || rename.Data.Profiles[0] != p || rename.Data.Profiles[1].Name == rename.Data.Profiles[2].Name {
		t.Fatal("duplicate copies not independently renamed")
	}
	if _, err := req.plan(b, base, profile.Overwrite); err == nil {
		t.Fatal("ambiguous overwrite accepted")
	}
	b.Profiles = b.Profiles[:1]
	for _, change := range []string{"none", "user", "route"} {
		candidate := b
		candidate.Profiles = slices.Clone(b.Profiles)
		row := &candidate.Profiles[0]
		switch change {
		case "user":
			row.User = "changed"
		case "route":
			row.RoutePending, row.Auth, row.AuthHint = true, "pending", "password"
		}
		plan, err := req.plan(candidate, base, profile.Overwrite)
		got, ok := plan.Data.Find(p.ID)
		if err != nil || !ok || got.RoutePending != row.RoutePending || (got.CredentialRef == p.CredentialRef) != (change == "none") ||
			(len(plan.Data.Retired) == 1) != (change != "none") || base.Profiles[0] != p {
			t.Fatalf("wrong binding for %s", change)
		}
	}
}

func TestImportTabbyOverwritePreservesNestedGroupFolds(t *testing.T) {
	src, err := readTabby(tabbyFile(t, tabbyFixture))
	if err != nil {
		t.Fatal(err)
	}
	v := newImportView(src)
	b, err := v.snapshot().selection()
	if err != nil {
		t.Fatal(err)
	}
	old := profile.Profile{ID: "local", Group: "Tabby/Lab/开发", Name: "direct", Host: "127.0.0.1", Port: 2022, User: "tester", Auth: "password"}
	base := profile.Data{Version: 2, Profiles: []profile.Profile{old}, Groups: []profile.Group{
		{Path: "Tabby"}, {Path: "Tabby/Lab", Folded: true}, {Path: old.Group, Folded: true},
	}}
	want := slices.Clone(base.Groups)
	plan, err := v.request().plan(b, base, profile.Overwrite)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := plan.Data.Find(old.ID); !ok || got.Port != 22 {
		t.Fatal("expected the nested session to be overwritten in place")
	}
	if !slices.Equal(plan.Data.Groups, want) || !slices.Equal(base.Groups, want) {
		t.Fatalf("Tabby overwrite changed group folds: %+v", plan.Data.Groups)
	}

	// Hoptern backups carry their own fold state and must still restore it.
	backup := base.Backup(profile.BackupParts{Profiles: true})
	backup.Groups[2].Folded = false
	restored, err := (importCredentials{}).plan(backup, base, profile.Overwrite)
	if err != nil || !restored.Data.Groups[1].Folded || restored.Data.Groups[2].Folded {
		t.Fatal("backup overwrite ignored the saved group folds", err)
	}
}

func TestImportTabbyOverwriteRequiresConfirmation(t *testing.T) {
	a, w := fixtureWindow(t)
	old := profile.Profile{ID: "original", Name: "node", Group: "Tabby", Host: "127.0.0.1", Port: 22, User: "tester", Auth: "agent"}
	a.data = a.data.With(old, false)
	a.importFiles([]string{tabbyFile(t, "profiles: [{type: ssh, name: node, options: {host: 127.0.0.1, user: tester, auth: agent, jumpHost: omitted}}]")})
	awaitTabby(t, w, "Duplicates 1")
	clickTabby(t, w, "Skip")
	clickTabby(t, w, "Overwrite")
	clickTabby(t, w, "Import")
	if !w.HasText("remove saved jumps") || !w.HasText("Confirm the options above first") || a.writing || a.data.Profiles[0] != old {
		t.Fatal("unconfirmed overwrite changed the existing profile")
	}
}

func TestImportTabbyInlineRetry(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	a, w := fixtureWindow(t)
	if err := w.Focus("Find connections"); err != nil {
		t.Fatal(err)
	}
	path := tabbyFile(t, tabbyFixture)
	empty := tabbyFile(t, "")
	choices := make(chan []string, 2)
	choices <- []string{empty}
	choices <- []string{path}
	open := func(o mygo.OpenDialogOptions) ([]string, error) {
		if o.Multiple || o.Directory || len(o.Filters) != 1 || !slices.Equal(o.Filters[0].Extensions, []string{"yaml", "yml"}) {
			t.Error("wrong picker")
		}
		select {
		case choice := <-choices:
			return choice, nil
		default:
			t.Error("duplicate picker")
			return nil, nil
		}
	}
	const local = "Open local Tabby configuration"
	const choose = "Choose configuration file…"
	a.chooseImportSource(open)
	w.Frame()
	owner := a.dialogs[0]
	clickTabby(t, w, local)
	awaitTabby(t, w, "4 MiB")
	if !a.modal.Peek() || len(a.dialogs) != 1 || owner != a.dialogs[0] || a.notice.Peek().text != "" || !w.HasText(choose) {
		t.Fatal("local failure escaped the source chooser")
	}
	clickTabby(t, w, choose)
	awaitTabby(t, w, "configuration is empty")
	if w.HasText("4 MiB") || a.notice.Peek().text != "" {
		t.Fatal("picker error was not local")
	}
	clickTabby(t, w, choose)
	awaitTabby(t, w, "Tabby sessions")
	if len(a.dialogs) != 1 || w.HasText("configuration is empty") || a.writing {
		t.Fatal("stale error or duplicate preview")
	}
	clickTabby(t, w, "Cancel")
	w.Frame()
	if !w.Focused("Find connections") || a.modal.Peek() {
		t.Fatal("lost focus after preview")
	}
	a.chooseImportSource(open)
	w.Frame()
	clickTabby(t, w, local)
	awaitTabby(t, w, "4 MiB")
	clickTabby(t, w, "Cancel")
	a.openMappings("")
	w.Frame()
	if w.HasText("4 MiB") || a.notice.Peek().text != "" {
		t.Fatal("error followed the user to mappings")
	}
	a.chooseImportSource(open)
	w.Frame()
	if w.HasText("4 MiB") || !w.HasText(local) {
		t.Fatal("error survived reopening")
	}
}

func TestImportTabbyLatePicker(t *testing.T) {
	a, w := jumpEditor(t)
	release := make(chan struct{})
	path := tabbyFile(t, tabbyFixture)
	a.chooseImportSource(func(mygo.OpenDialogOptions) ([]string, error) {
		<-release
		return []string{path}, nil
	})
	w.Frame()
	clickTabby(t, w, "Choose Tabby configuration (.yaml, .yml)…")
	if !a.modal.Peek() {
		close(release)
		t.Fatal("source chooser closed before picker finished")
	}
	a.cancelForm()
	w.Frame()
	a.chooseImportSource(nil)
	w.Frame()
	owner := a.dialogs[0]
	close(release)
	a.jobs.Wait()
	w.Frame()
	if len(a.dialogs) != 1 || a.dialogs[0] != owner || w.HasText("Tabby sessions") {
		t.Fatal("late picker changed the new dialog")
	}
}

func TestImportTabbyCancelPickerAndRetryLocal(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	a, w := jumpEditor(t)
	a.language.Set("zh")
	w.Resize(480, 340)
	calls := 0
	a.chooseImportSource(func(mygo.OpenDialogOptions) ([]string, error) {
		calls++
		return nil, nil
	})
	w.Frame()
	if err := w.Focus("打开本机 Tabby 配置"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyEnter)
	awaitTabby(t, w, "4 MiB")
	clickTabby(t, w, "选择配置文件…")
	a.jobs.Wait()
	w.Frame()
	if calls != 1 || !w.HasText("4 MiB") || !w.HasText("打开本机 Tabby 配置") {
		t.Fatal("picker cancel lost inline retry")
	}
	if err := os.Mkdir(filepath.Join(root, "tabby"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tabby", "config.yaml"), []byte(tabbyFixture), 0600); err != nil {
		t.Fatal(err)
	}
	clickTabby(t, w, "打开本机 Tabby 配置")
	awaitTabby(t, w, "Tabby 会话")
	if w.HasText("4 MiB") || a.notice.Peek().text != "" {
		t.Fatal("local retry retained an error")
	}
}

func TestImportTabbyFirstManualErrorKeyboardRetry(t *testing.T) {
	a, w := fixtureWindow(t)
	if err := w.Focus("Find connections"); err != nil {
		t.Fatal(err)
	}
	files := make(chan string, 2)
	files <- tabbyFile(t, "profiles: [")
	files <- tabbyFile(t, tabbyFixture)
	a.chooseImportSource(func(mygo.OpenDialogOptions) ([]string, error) {
		select {
		case path := <-files:
			return []string{path}, nil
		default:
			t.Error("extra picker")
			return nil, nil
		}
	})
	w.Frame()
	if err := w.Focus("Choose Tabby configuration (.yaml, .yml)…"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyEnter)
	awaitTabby(t, w, "Invalid or unsupported Tabby YAML")
	if !w.Focused("Choose configuration file…") || a.notice.Peek().text != "" {
		t.Fatal("first manual error lost keyboard retry")
	}
	w.Key(0, ui.KeyEnter)
	awaitTabby(t, w, "Tabby sessions")
	if w.HasText("Invalid or unsupported Tabby YAML") || len(a.dialogs) != 1 {
		t.Fatal("retry left a stale chooser")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if !w.Focused("Find connections") {
		t.Fatal("preview lost original focus owner")
	}
}
