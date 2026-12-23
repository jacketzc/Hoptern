package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/sshconfig"
)

func TestConfigProfilesResolveJumpWithoutSaving(t *testing.T) {
	a := &app{}
	a.sshConfigs = []profile.Profile{
		{ID: sshconfig.ID("本地66"), Name: "本地66", Group: sshconfig.Group, Host: "192.168.66.66", Port: 22, User: "root", JumpID: sshconfig.ID("abc"), Keepalive: 30},
		{ID: sshconfig.ID("abc"), Name: "abc", Group: sshconfig.Group, Host: "192.168.6.2", Port: 22, User: "root", Keepalive: 30},
	}
	p, ok := a.saved(sshconfig.ID("本地66"))
	if !ok || p.Name != "本地66" {
		t.Fatalf("config profile not resolved: %+v %v", p, ok)
	}
	target := a.destination(p)
	if target.Host != "192.168.66.66" || target.Jump.Host != "192.168.6.2" || target.Keepalive != 30 {
		t.Fatalf("wrong route: %+v", target)
	}
	if len(a.data.Profiles) != 0 {
		t.Fatal("config profiles must not be persisted in saved data")
	}
	if len(a.allData().Profiles) != 2 {
		t.Fatalf("read-only projection lost entries: %+v", a.allData().Profiles)
	}
}

func TestSSHConfigStartsFolded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	const alias = "loopback-test"
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host "+alias+"\n  HostName 127.0.0.1\n  User fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a, w := fixtureWindow(t)
	a.refreshSSHConfig()
	w.Frame()
	if len(a.sshConfigs) != 1 || !w.HasText(sshconfig.Group) || w.HasText(alias) {
		t.Fatal("expected only the SSH config heading")
	}
	a.query.Set(alias)
	w.Frame()
	if !w.HasText(alias) {
		t.Fatal("search missed a folded host")
	}
	a.query.Set("")
	w.Frame()
	if w.HasText(alias) {
		t.Fatal("search expanded the group")
	}
	if err := w.Click(sshconfig.Group); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	a.refreshSSHConfig()
	w.Frame()
	if !w.HasText(alias) {
		t.Fatal("refresh should keep the group expanded")
	}
	if err := w.Click(sshconfig.Group); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if w.HasText(alias) {
		t.Fatal("host still visible after folding")
	}
}
