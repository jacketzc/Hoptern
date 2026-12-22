package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type row struct {
	Name, Host, User, KeyPath, JumpID string
	Port, Keepalive                  int
}

func loadText(t *testing.T, text string) []row {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	profiles, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]row, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, row{p.Name, p.Host, p.User, p.KeyPath, p.JumpID, p.Port, p.Keepalive})
	}
	return out
}

func TestLoadExample(t *testing.T) {
	list := loadText(t, `Host *
ServerAliveInterval 30
ServerAliveCountMax 6
TCPKeepAlive yes
Host 本地66
HostName 192.168.66.66
Port 22
User root
IdentityFile ~/.ssh/id_ed25519
ProxyJump abc
Host abc
HostName 192.168.6.2
Port 22
User root
`)
	if len(list) != 2 {
		t.Fatalf("want 2 hosts, got %d: %+v", len(list), list)
	}
	first, second := list[0], list[1]
	if first.Name != "本地66" || first.Host != "192.168.66.66" || first.User != "root" || first.Port != 22 {
		t.Fatalf("unexpected first host: %+v", first)
	}
	if !filepath.IsAbs(first.KeyPath) || !strings.HasSuffix(first.KeyPath, filepath.Join(".ssh", "id_ed25519")) {
		t.Fatalf("identity file not expanded: %q", first.KeyPath)
	}
	if first.JumpID != ID("abc") {
		t.Fatalf("wrong jump: %q", first.JumpID)
	}
	if first.Keepalive != 30 {
		t.Fatalf("Host * keepalive not inherited: %d", first.Keepalive)
	}
	if second.Name != "abc" || second.Host != "192.168.6.2" || second.JumpID != "" || second.Keepalive != 30 {
		t.Fatalf("unexpected jump host: %+v", second)
	}
}

func TestWildcardNegationAndPrecedence(t *testing.T) {
	list := loadText(t, `Host web-*
  User web
Host web-01
  HostName 10.0.0.1
Host * !web-*
  User other
Host gateway
  HostName 10.0.0.2
`)
	if len(list) != 2 {
		t.Fatalf("want 2 hosts, got %+v", list)
	}
	if list[0].Name != "web-01" || list[0].User != "web" || list[0].Host != "10.0.0.1" {
		t.Fatalf("wildcard host failed: %+v", list[0])
	}
	if list[1].Name != "gateway" || list[1].User != "other" {
		t.Fatalf("negated wildcard failed: %+v", list[1])
	}
}

func TestFirstValueWins(t *testing.T) {
	list := loadText(t, `Host *
  Port 2200
Host alpha
  Port 2222
`)
	if len(list) != 1 || list[0].Port != 2200 {
		t.Fatalf("first obtained value must win: %+v", list)
	}
}

func TestProxyJumpWithoutHostBlock(t *testing.T) {
	list := loadText(t, `Host alpha
  HostName 10.0.0.1
  ProxyJump jumpuser@gate:2222
`)
	if len(list) != 2 {
		t.Fatalf("want host and generated jump, got %+v", list)
	}
	if list[0].JumpID != ID("gate") {
		t.Fatalf("wrong jump id: %q", list[0].JumpID)
	}
	jump := list[1]
	if jump.Name != "gate" || jump.Host != "gate" || jump.User != "jumpuser" || jump.Port != 2222 {
		t.Fatalf("unexpected generated jump: %+v", jump)
	}
}

func TestMixedCaseAlias(t *testing.T) {
	list := loadText(t, `Host MixedCaseHost
  HostName 192.0.2.10
  Port 2222
  User test.user
  IdentityFile ~/.ssh/id_ed25519
`)
	if len(list) != 1 {
		t.Fatalf("want 1 host, got %+v", list)
	}
	got := list[0]
	if got.Name != "MixedCaseHost" || got.Host != "192.0.2.10" || got.Port != 2222 || got.User != "test.user" {
		t.Fatalf("mixed-case Host block not applied: %+v", got)
	}
	if got.KeyPath == "" {
		t.Fatal("IdentityFile not applied")
	}
}

func TestMissingFile(t *testing.T) {
	profiles, err := Load(filepath.Join(t.TempDir(), "missing"))
	if err != nil || len(profiles) != 0 {
		t.Fatalf("missing config: %v %+v", err, profiles)
	}
}

func TestExpand(t *testing.T) {
	got := expand("~/keys/%h_%u", "/home/tester", "host.example", "root")
	if got != filepath.Join("/home/tester", "keys", "host.example_root") {
		t.Fatalf("unexpected expansion: %q", got)
	}
	if got := expand("%%d", "/home/tester", "h", "u"); got != "%d" {
		t.Fatalf("escaped token changed: %q", got)
	}
}
