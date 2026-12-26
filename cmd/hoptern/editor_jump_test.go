package main

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// Keep the writer paused so even a transient save before consent is observable.
func jumpEditor(t *testing.T) (*app, *ui.Tester) {
	dir := t.TempDir()
	data, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	a := &app{
		dir: dir, data: data, saves: make(chan writeRequest, 1),
		current: ui.NewSignal[*tab](nil), modal: ui.NewSignal(false), language: ui.NewSignal("en"),
		selected: ui.NewSignal(""), treeRev: ui.NewSignal(0), notice: ui.NewSignal(message{}), warnings: ui.NewSignalFunc([]warning(nil), nil), revision: ui.NewSignal(0),
	}
	w := ui.NewTester(func() { a.c = ui.Current(); a.dialogHost() }, 950, 680)
	t.Cleanup(w.Close)
	w.Frame()
	return a, w
}

func jumpClick(t *testing.T, w *ui.Tester, label string) {
	t.Helper()
	if err := w.Click(label); err != nil {
		t.Fatal(err)
	}
	w.Frame()
}

func jumpType(t *testing.T, w *ui.Tester, label, value string) {
	t.Helper()
	r, ok := w.Find(label)
	if !ok {
		t.Fatal("missing field", label)
	}
	w.ClickAt(ui.Point{X: r.X + r.W + 40, Y: r.Center().Y})
	w.Key(ui.Ctrl, ui.KeyA)
	w.Type(value)
	w.Frame()
}

func TestImportJumpEditor(t *testing.T) {
	for _, kind := range []string{"plain", "encrypted"} {
		t.Run(kind, func(t *testing.T) {
			a, w := jumpEditor(t)
			src := jumpImportSource()
			path := localImportKey(t, "gateway.pem", kind == "encrypted")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			id := archive.KeyID(raw)
			src.Backup.Profiles[0].Auth, src.Backup.Profiles[0].KeyPath = "key", path
			src.Auth["J"] = archive.Secret{KeyID: id}
			src.Keys = map[string][]byte{id: raw}
			pass := rand.Text()
			encoded, err := archive.Encode(src.Payload, pass)
			if err != nil {
				t.Fatal(err)
			}
			src.Payload, err = archive.Decode(encoded, pass)
			if err != nil {
				t.Fatal(err)
			}
			v := newImportView(src)
			v.checked["J"].Set(false)
			plan, req := jumpImportPlan(t, v, a.data, profile.Skip)
			vault := &restoreVault{}
			a.data, err = a.restore.commit(req, a.dir, a.dir, vault)
			if err != nil {
				t.Fatal(err)
			}
			j, _ := a.data.Find(plan.IDs["J"])
			p, _ := a.data.Find(plan.IDs["T"])
			if j.Auth != "pending" || j.KeyPath != "" || len(vault.put) != 1 || vault.put[0].ID != p.ID || p.Binding != a.data.Binding(p) || p.CredentialRef == "" {
				t.Fatal("wrong import scope")
			}
			file := filepath.Join(a.dir, "profiles.json")
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			a.editor(j)
			w.Frame()
			jumpType(t, w, "Key path", path)
			for _, action := range []string{"Cancel", "Escape", "Close", "Window", "Enter", "confirm"} {
				jumpClick(t, w, "Save")
				if !w.HasText("Clear credentials and save") || !w.HasText("Gateway") || !w.HasText("Target") || !w.HasText("re-enter") || len(a.saves) != 0 {
					t.Fatal("missing impact confirmation before save")
				}
				switch action {
				case "Window":
					a.closeWindow()
				case "Escape":
					w.Key(0, ui.KeyEscape)
				case "Enter":
					w.Key(0, ui.KeyEnter)
				case "confirm":
					jumpClick(t, w, "Clear credentials and save")
					continue
				default:
					jumpClick(t, w, action)
				}
				w.Frame()
				b, e := os.ReadFile(file)
				q, _ := a.data.Find(p.ID)
				if e != nil || !bytes.Equal(before, b) || p != q || len(a.data.Retired) != 0 || len(a.saves) != 0 || !a.modal.Peek() || w.HasText("Clear credentials and save") || !w.HasText("Key path") {
					t.Fatal("cancel lost draft or changed state", action)
				}
			}
			if len(a.saves) != 1 || a.modal.Peek() {
				t.Fatal("save not completed")
			}
			close(a.saves)
			a.writeLoop(vault)
			w.Frame()
			loaded, l, err := profile.Load(a.dir)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			updated, _ := loaded.Find(j.ID)
			target, _ := loaded.Find(p.ID)
			if updated.KeyPath != path || updated.Method() != "key" || target.CredentialRef != "" || target.Binding != "" || !slices.Equal(vault.deleted, []string{p.CredentialRef}) {
				t.Fatal("incorrect confirmed save or retirement")
			}
		})
	}
}

func jumpWithTargets(a *app) profile.Profile {
	j := profile.Profile{ID: "J", Name: "Gateway", Host: "127.0.0.1", Port: 2221, Auth: "password", User: "jump"}
	a.data = a.data.With(j, false)
	for _, group := range []string{"Dev", "Prod", "Empty", "Direct"} {
		p := profile.Profile{ID: group, Group: group, Name: "Web", Host: "127.0.0.1", Port: 2222, User: "test", Auth: "password", JumpID: j.ID}
		if group == "Direct" {
			p.JumpID = ""
		}
		if group == "Prod" {
			p.Auth = "key"
			p.KeyPath = filepath.Join(a.dir, "external")
		}
		if group != "Empty" {
			p.CredentialRef = rand.Text()
			p.Binding = a.data.Binding(p)
		}
		a.data = a.data.With(p, false)
	}
	return j
}

func TestJumpEditorScope(t *testing.T) {
	a, w := jumpEditor(t)
	j := jumpWithTargets(a)
	a.data.Retired = []profile.Retired{{ID: "old", Ref: "old"}}
	a.language.Set("zh")
	a.editor(j)
	w.Frame()
	jumpType(t, w, "用户名", "new-user")
	jumpClick(t, w, "保存")
	if !w.HasText("2 个连接") || !w.HasText("Dev / Web") || !w.HasText("Prod / Web") || w.HasText("Empty / Web") || w.HasText("Direct / Web") || len(a.saves) != 0 {
		t.Fatal("wrong affected connections")
	}
	p, _ := a.data.Find("Empty")
	p.CredentialRef = rand.Text()
	p.Binding = a.data.Binding(p)
	a.data = a.data.With(p, false)
	jumpClick(t, w, "清除凭据并保存")
	if !w.HasText("受影响的连接已改变") || len(a.saves) != 0 || len(a.data.Retired) != 1 {
		t.Fatal("stale consent accepted")
	}
	jumpClick(t, w, "保存")
	if !w.HasText("3 个连接") || !w.HasText("Empty / Web") {
		t.Fatal("stale scope")
	}
	jumpClick(t, w, "清除凭据并保存")
	direct, _ := a.data.Find("Direct")
	if direct.CredentialRef == "" || direct.Binding != a.data.Binding(direct) || len(a.data.Retired) != 4 || len(a.saves) != 1 {
		t.Fatal("wrong retirement scope")
	}
}

func TestJumpEditorSaveActions(t *testing.T) {
	a, w := jumpEditor(t)
	j := jumpWithTargets(a)
	a.editor(j)
	w.Frame()
	jumpType(t, w, "Name", "Renamed")
	jumpType(t, w, "Group", "New")
	jumpClick(t, w, "Save")
	if len(a.saves) != 1 || len(a.data.Retired) != 0 || a.modal.Peek() {
		t.Fatal("metadata edit affected credentials")
	}
	<-a.saves
	j, _ = a.data.Find(j.ID)
	a.editor(j)
	w.Frame()
	jumpType(t, w, "Username", "changed")
	if err := w.Focus("Remember password on save"); err != nil {
		t.Fatal(err)
	}
	w.Key(ui.Shift, ui.KeyTab)
	if !w.Focused("Password") {
		t.Fatal("expected password input")
	}
	w.Type(rand.Text())
	w.Key(0, ui.KeyEnter)
	w.Frame()
	for _, action := range []string{"Enter", "Save & connect"} {
		if action != "Enter" {
			jumpClick(t, w, action)
		}
		if !w.HasText("connect to this jump host after saving") || len(a.tabs) != 0 || len(a.saves) != 0 {
			t.Fatal("unconfirmed connection", action)
		}
		jumpClick(t, w, "Cancel")
	}
	jumpClick(t, w, "Port mappings")
	jumpClick(t, w, "Save profile & manage mappings")
	if !w.HasText("Port mappings will open after saving") || len(a.tabs) != 0 || len(a.saves) != 0 {
		t.Fatal("unconfirmed mapping action")
	}
	jumpClick(t, w, "Clear credentials and save")
	if len(a.tabs) != 1 || a.tabs[0].mappingFilter.Peek() != j.ID || len(a.saves) != 1 {
		t.Fatal("lost mapping action")
	}
	a.tabs[0].cancel()
}

func TestJumpEditorFailedWrite(t *testing.T) {
	a, w := jumpEditor(t)
	j := jumpWithTargets(a)
	a.editor(j)
	w.Frame()
	jumpType(t, w, "Username", "changed")
	jumpClick(t, w, "Save")
	jumpClick(t, w, "Clear credentials and save")
	if err := os.Mkdir(filepath.Join(a.dir, "profiles.json"), 0700); err != nil {
		t.Fatal(err)
	}
	store := &testVault{}
	close(a.saves)
	a.writeLoop(store)
	w.Frame()
	if a.saveErr == nil || len(store.deleted) != 0 {
		t.Fatal("failed save retired credentials")
	}
}

func TestJumpEditorLongList(t *testing.T) {
	a, w := jumpEditor(t)
	j := jumpWithTargets(a)
	p, _ := a.data.Find("Dev")
	for i := range 50 {
		p.ID = strconv.Itoa(i)
		p.Name = "Node-" + p.ID
		p.Binding = a.data.Binding(p)
		a.data = a.data.With(p, false)
	}
	a.editor(j)
	w.Frame()
	jumpType(t, w, "Username", "changed")
	jumpClick(t, w, "Save")
	w.Resize(600, 400)
	w.Frame()
	if !w.HasText("52 affected") {
		t.Fatal("incorrect impact count")
	}
	w.Scroll(ui.Point{X: 300, Y: 200}, 0, 5000)
	last, ok := w.Find("Dev / Node-49 · " + endpoint(p))
	button, found := w.Find("Clear credentials and save")
	if !ok || !found || last.Center().Y <= 0 || last.Center().Y >= button.Y || button.Center().Y > 400 {
		t.Fatal("unreachable end of list", last, button)
	}
	w.ClickAt(button.Center())
	w.ClickAt(button.Center())
	w.Frame()
	if a.treeRev.Peek() != 1 || len(a.saves) != 1 || len(a.data.Retired) != 52 {
		t.Fatal("expected one save")
	}
}

func TestJumpEditorIgnoresUnboundTargets(t *testing.T) {
	a, w := jumpEditor(t)
	j := jumpWithTargets(a)
	for i, p := range a.data.Profiles {
		if p.JumpID == j.ID && p.CredentialRef != "" {
			a.data.Profiles[i].Binding = "stale"
		}
	}
	a.editor(j)
	w.Frame()
	jumpType(t, w, "Username", "changed")
	jumpClick(t, w, "Save")
	if len(a.saves) != 1 || a.modal.Peek() {
		t.Fatal("prompted for an already invalid or absent credential")
	}
}

func TestJumpEditorSameLabel(t *testing.T) {
	a, w := jumpEditor(t)
	j := jumpWithTargets(a)
	p, _ := a.data.Find("Dev")
	p.ID = "duplicate"
	p.Binding = a.data.Binding(p)
	a.data = a.data.With(p, false)
	a.editor(j)
	w.Frame()
	jumpType(t, w, "Username", "changed")
	jumpClick(t, w, "Save")
	if !w.HasText("ID: Dev") || !w.HasText("ID: duplicate") || w.HasText("ID: Prod") {
		t.Fatal("identical rows need distinct identifiers")
	}
}

func TestJumpEditorRemember(t *testing.T) {
	for _, failAt := range []int{0, 1} {
		t.Run(strconv.Itoa(failAt), func(t *testing.T) {
			a, w := jumpEditor(t)
			j := jumpWithTargets(a)
			target, _ := a.data.Find("Dev")
			a.editor(j)
			w.Frame()
			jumpType(t, w, "Username", "changed")
			jumpClick(t, w, "Remember password on save")
			w.Key(ui.Shift, ui.KeyTab)
			w.Type(rand.Text())
			jumpClick(t, w, "Port mappings")
			jumpClick(t, w, "Save profile & manage mappings")
			jumpClick(t, w, "Cancel")
			if a.writing || len(a.saves) != 0 || len(a.tabs) != 0 {
				t.Fatal("premature write or follow-up")
			}
			jumpClick(t, w, "Save profile & manage mappings")
			jumpClick(t, w, "Clear credentials and save")
			if !a.writing || len(a.saves) != 1 || len(a.tabs) != 0 {
				t.Fatal("expected one deferred credential transaction")
			}
			store := &restoreVault{failAt: failAt}
			close(a.saves)
			a.writeLoop(store)
			a.saves = make(chan writeRequest, 1)
			w.Frame()
			w.Frame()
			if a.writing || len(store.put) != 1 || store.put[0].ID != j.ID {
				t.Fatal("wrong credential transaction")
			}
			saved, _ := a.data.Find(j.ID)
			dep, _ := a.data.Find(target.ID)
			if failAt != 0 {
				if saved != j || dep != target || slices.Contains(store.deleted, target.CredentialRef) || len(a.tabs) != 0 || !a.modal.Peek() {
					t.Fatal("failed remember lost old credential or continued")
				}
				return
			}
			if saved.CredentialRef != store.put[0].Ref || dep.CredentialRef != "" || !slices.Contains(store.deleted, target.CredentialRef) || len(a.tabs) != 1 || a.tabs[0].mappingFilter.Peek() != j.ID {
				t.Fatal("wrong save or follow-up")
			}
			a.tabs[0].cancel()
		})
	}
}
