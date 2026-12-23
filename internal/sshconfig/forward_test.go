package sshconfig

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestLoadWithForwards(t *testing.T) {
	text := `Host *
  DynamicForward 1080
Host my-jump-server
  HostName jump.example.com
  User your_username
  LocalForward 8080 intranet.server:80
  LocalForward *:9090 db.internal:5432
  RemoteForward 3333 localhost:22
  DynamicForward 1081
Host other
  HostName other.example.com
  LocalForward 7000 service.internal:7000
`
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	profiles, forwards, err := LoadWithForwards(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 2 {
		t.Fatalf("want 2 profiles, got %+v", profiles)
	}
	got := forwards["my-jump-server"]
	want := []Forward{
		{Kind: profile.SOCKS, ListenIP: "127.0.0.1", Port: 1080},
		{Kind: profile.Local, ListenIP: "127.0.0.1", Port: 8080, Host: "intranet.server", TargetPort: 80},
		{Kind: profile.Local, ListenIP: "0.0.0.0", Port: 9090, Host: "db.internal", TargetPort: 5432},
		{Kind: profile.Remote, ListenIP: "127.0.0.1", Port: 3333, Host: "localhost", TargetPort: 22},
		{Kind: profile.SOCKS, ListenIP: "127.0.0.1", Port: 1081},
	}
	if len(got) != len(want) {
		t.Fatalf("want %d forwards, got %d: %+v", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("forward %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	other := forwards["other"]
	if len(other) != 2 || other[0].Port != 1080 || other[1].Port != 7000 {
		t.Fatalf("Host * accumulation failed for other: %+v", other)
	}
}

func TestForwardCommentNaming(t *testing.T) {
	text := `# block header comment
Host *
  # global SOCKS proxy
  DynamicForward 1080
Host named
  # first comment
  # second comment
  LocalForward 8080 intranet.server:80
  # orphan comment

  RemoteForward 3333 localhost:22
  LocalForward 8081 next:80 # inline note
  # comment above host header
Host other
  DynamicForward 1081
  # 英文注释
  # 中文映射名称
  LocalForward 9000 db.internal:9000
`
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	_, forwards, err := LoadWithForwards(path)
	if err != nil {
		t.Fatal(err)
	}
	got := forwards["named"]
	if len(got) != 4 {
		t.Fatalf("want 4 named forwards (incl. Host *), got %+v", got)
	}
	if name := ForwardName(got[1]); name != "second comment" {
		t.Fatalf("want only the immediately preceding comment, got %q", name)
	}
	if got[1].Comment != "second comment" {
		t.Fatalf("unexpected comment field: %+v", got[1])
	}
	if name := ForwardName(got[2]); name != "Remote 127.0.0.1:3333 → localhost:22" {
		t.Fatalf("blank line must break comment association, got %q", name)
	}
	if name := ForwardName(got[3]); name != "Local 127.0.0.1:8081 → next:80" {
		t.Fatalf("directive above must not reuse earlier comment, got %q", name)
	}
	other := forwards["other"]
	if len(other) != 3 {
		t.Fatalf("want 3 other forwards (incl. Host *), got %+v", other)
	}
	if name := ForwardName(other[0]); name != "global SOCKS proxy" {
		t.Fatalf("Host * comment label = %q", name)
	}
	if name := ForwardName(other[1]); name != "SOCKS5 127.0.0.1:1081" {
		t.Fatalf("comment above Host header must not leak, got %q", name)
	}
	if name := ForwardName(other[2]); name != "中文映射名称" {
		t.Fatalf("UTF-8 comment label = %q", name)
	}
}

func TestParseForwardBindAddresses(t *testing.T) {
	cases := []struct {
		keyword, value string
		ok             bool
		want           Forward
	}{
		{"LocalForward", "[::1]:8080 [2001:db8::1]:80", true, Forward{Kind: profile.Local, ListenIP: "::1", Port: 8080, Host: "2001:db8::1", TargetPort: 80}},
		{"LocalForward", ":8080 example.com:80", true, Forward{Kind: profile.Local, ListenIP: "127.0.0.1", Port: 8080, Host: "example.com", TargetPort: 80}},
		{"DynamicForward", "*:1080", true, Forward{Kind: profile.SOCKS, ListenIP: "0.0.0.0", Port: 1080}},
		{"LocalForward", "/tmp/sock example.com:80", false, Forward{}},
		{"LocalForward", "8080 example.com:99999", false, Forward{}},
		{"DynamicForward", "8080 extra", false, Forward{}},
	}
	for _, tc := range cases {
		got, ok := parseForward(tc.keyword, tc.value)
		if ok != tc.ok || (tc.ok && got != tc.want) {
			t.Fatalf("%s %q = %+v %t, want %+v %t", tc.keyword, tc.value, got, ok, tc.want, tc.ok)
		}
	}
}

func TestMatchBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(`Host * !second
 DynamicForward 1001
Host first
 # first label
 LocalForward 1002 localhost:22
mAtCh user other
 User leaked
 HostName wrong
 RemoteForward 1003 localhost:22
 # ignored
Host second
 User second
 DynamicForward 1004
`), 0600); err != nil {
		t.Fatal(err)
	}
	hosts, rules, err := LoadWithForwards(path)
	if err != nil || len(hosts) != 2 || hosts[0].Host != "first" || hosts[0].User == "leaked" || hosts[1].User != "second" || len(rules["first"]) != 2 || rules["first"][0].Port != 1001 || rules["first"][1].Comment != "first label" || len(rules["second"]) != 1 || ForwardName(rules["second"][0]) != "SOCKS5 127.0.0.1:1004" {
		t.Fatal("Match crossed Host boundary", err)
	}
}

func TestMatchEqualsBoundary(t *testing.T) {
	for _, sep := range []string{"=", "= ", " = ", " ="} {
		blocks, err := parse("Host first\nmAtCh" + sep + "user other\n User leaked\n DynamicForward 1080\n # ignored\nHost=second\n User second\n DynamicForward 1081\n")
		next := resolveForwards("second", blocks)
		if err != nil || resolve("first", blocks)["user"] != "" || len(resolveForwards("first", blocks)) != 0 || resolve("second", blocks)["user"] != "second" || len(next) != 1 || next[0].Comment != "" {
			t.Errorf("scope failed for separator %q", sep)
		}
	}
}
