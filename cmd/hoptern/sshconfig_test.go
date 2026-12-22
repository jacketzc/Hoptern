package main

import (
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
