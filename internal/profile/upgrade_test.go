package profile

import (
	"os"
	"path/filepath"
	"testing"
)

// The 0.1.2 schema predates the optional Ctrl+W and Git Bash preferences.
// Check both the initial upgrade and a subsequent preferences write.
func TestUpgrade012Workspace(t *testing.T) {
	dir := t.TempDir()
	p := Profile{ID: "stable", Name: "Lab", Group: "Work", Host: "127.0.0.1", Port: 22, User: "demo", Auth: "password", CredentialRef: "vault-reference"}
	p.Binding = (Data{}).Binding(p)
	raw := `{"Version":2,"Profiles":[{"ID":"stable","Name":"Lab","Group":"Work","Host":"127.0.0.1","User":"demo","Port":22,"Auth":"password","CredentialRef":"vault-reference","Binding":"` + p.Binding + `"}],
 "Groups":[{"Path":"Work","Folded":true}],"Recent":["stable"],"Layout":{"SidebarWidth":284},
 "Settings":{"LocalShell":"custom-shell","Keys":{"close":"Ctrl+Alt+Right"},"Theme":"dark","WorkspaceLayout":"Classic","Zoom":125,"Points":14}}`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		d, lock, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		d = d.Reconcile()
		if len(d.Profiles) != 1 || d.Profiles[0] != p || len(d.Retired) != 0 || len(d.Groups) != 1 || !d.Groups[0].Folded || len(d.Recent) != 1 || d.Recent[0] != p.ID {
			lock.Close()
			t.Fatal("identity, credential binding or group changed")
		}
		s := d.Settings
		if s.CloseWithCtrlW || s.GitBashPath != "" || s.Keys["close"] != "Ctrl+Alt+Right" || s.LocalShell != "custom-shell" || s.Theme != "dark" || s.WorkspaceLayout != "Classic" || s.Zoom != 125 || d.Layout.SidebarWidth != 284 {
			lock.Close()
			t.Fatal("workspace settings changed")
		}
		err = d.Save(dir)
		lock.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}
