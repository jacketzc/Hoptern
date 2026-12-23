package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jacketzc/Hoptern/internal/sshconfig"
)

func writeSSHConfigFixture(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSSHConfigForwardsAreManualAndNotPersisted(t *testing.T) {
	a, w := fixtureWindow(t)
	path := writeSSHConfigFixture(t, `Host my-server
  HostName 127.0.0.1
  Port 1
  User tester
  LocalForward 8080 intranet.server:80
  RemoteForward 3333 localhost:22
  DynamicForward 1080
  LocalForward *:9090 db.internal:5432
`)
	if err := a.loadSSHConfigFrom(path); err != nil {
		t.Fatal(err)
	}
	rules := a.mappingRules()
	if len(rules) != 4 {
		t.Fatalf("want 4 config forwards, got %d: %+v", len(rules), rules)
	}
	if len(a.data.Mappings) != 0 {
		t.Fatal("config forwards must not be persisted")
	}
	for _, r := range rules {
		if r.ProfileID != sshconfig.ID("my-server") {
			t.Fatalf("wrong owner for %+v", r)
		}
		if _, ok := a.configMapping(r.ID); !ok {
			t.Fatalf("rule not marked read-only: %+v", r)
		}
		if r.OnConnect || r.OnLaunch {
			t.Fatalf("config forwards must not auto-start: %+v", r)
		}
		if r.ListenIP == "0.0.0.0" && r.Valid() {
			t.Fatal("non-loopback listener must require approval")
		}
	}
	a.openMappings("")
	w.Frame()
	if !w.HasText("SOCKS5 127.0.0.1:1080") {
		t.Fatal("config forward missing from Port mappings page")
	}
}

func TestSSHConfigForwardCommentNames(t *testing.T) {
	a, w := fixtureWindow(t)
	path := writeSSHConfigFixture(t, `Host my-server
  HostName 127.0.0.1
  Port 1
  # 内网 Web 服务
  LocalForward 8080 intranet.server:80
  # 旧名称
  # 新名称
  DynamicForward 1080
  RemoteForward 3333 localhost:22
`)
	if err := a.loadSSHConfigFrom(path); err != nil {
		t.Fatal(err)
	}
	if len(a.sshConfigMappings) != 3 {
		t.Fatalf("want 3 mappings, got %+v", a.sshConfigMappings)
	}
	if got := a.sshConfigMappings[0].Name; got != "内网 Web 服务" {
		t.Fatalf("mapping 0 name = %q", got)
	}
	if got := a.sshConfigMappings[1].Name; got != "新名称" {
		t.Fatalf("mapping 1 name = %q", got)
	}
	if got := a.sshConfigMappings[2].Name; got != "Remote 127.0.0.1:3333 → localhost:22" {
		t.Fatalf("mapping 2 fallback name = %q", got)
	}
	if len(a.data.Mappings) != 0 {
		t.Fatal("named config forwards must not be persisted")
	}
	a.openMappings("")
	w.Frame()
	for _, name := range []string{"内网 Web 服务", "新名称", "Remote 127.0.0.1:3333 → localhost:22"} {
		if !w.HasText(name) {
			t.Fatalf("Port mappings page missing name %q", name)
		}
	}
}

func TestSSHConfigForwardNonLoopbackApproval(t *testing.T) {
	a, w := fixtureWindow(t)
	// Exercise consent without ever allowing a transport or public bind.
	a.ssh.Close()
	path := writeSSHConfigFixture(t, `Host my-server
  HostName 127.0.0.1
  Port 1
  User tester
  LocalForward *:9090 db.internal:5432
`)
	if err := a.loadSSHConfigFrom(path); err != nil {
		t.Fatal(err)
	}
	r := a.sshConfigMappings[0]
	a.startMapping(r)
	w.Frame()
	if !a.modal.Peek() {
		t.Fatal("expected non-loopback approval dialog")
	}
	if a.runs[r.ID].running() {
		t.Fatal("listener started before approval")
	}
	if err := w.Click("Allow listener"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	approved, ok := a.configMapping(r.ID)
	if !ok || approved.ApprovedIP != "0.0.0.0" || !approved.Valid() {
		t.Fatalf("approval did not enable listener: %+v", approved)
	}
	reloadForwards(t, a, "Host my-server\n HostName 127.0.0.1\n Port 1\n User tester\n DynamicForward *:9090\n")
	if a.sshConfigMappings[0].Valid() {
		t.Fatal("approval reused")
	}
	a.startMapping(a.sshConfigMappings[0])
	w.Frame()
	if !a.modal.Peek() {
		t.Fatal("new listener needs consent")
	}
}

func TestRefreshSSHConfigStopsChangedForwards(t *testing.T) {
	a, _ := fixtureWindow(t)
	path := writeSSHConfigFixture(t, `Host my-server
  HostName 127.0.0.1
  Port 1
  User tester
  DynamicForward 1080
`)
	if err := a.loadSSHConfigFrom(path); err != nil {
		t.Fatal(err)
	}
	r := a.sshConfigMappings[0]
	a.runs[r.ID] = &mappingRun{rule: r, cancel: func() {}}
	if err := os.WriteFile(path, []byte(`Host my-server
  HostName 127.0.0.1
  Port 1
  User tester
`), 0600); err != nil {
		t.Fatal(err)
	}
	a.refreshSSHConfigUsing(func() error { return a.loadSSHConfigFrom(path) })
	if len(a.sshConfigMappings) != 0 {
		t.Fatalf("stale forwards after refresh: %+v", a.sshConfigMappings)
	}
	if run := a.runs[r.ID]; run == nil || !run.running() || !run.stopping {
		t.Fatal("removed forward must stay reserved until cancellation completes")
	}
}
