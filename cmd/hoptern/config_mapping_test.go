package main

import (
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

const configHost = "Host fixture\n HostName 127.0.0.1\n User tester\n Port 1\n"
const exposed = " LocalForward *:9090 localhost:80\n"

func reloadForwards(t *testing.T, a *app, text string) {
	t.Helper()
	path := writeSSHConfigFixture(t, text)
	a.refreshSSHConfigUsing(func() error {
		err := a.loadSSHConfigFrom(path)
		if err != nil {
			t.Fatal(err)
		}
		return err
	})
}

func TestVirtualMappingRestart(t *testing.T) {
	for _, action := range []string{"Save only", "Save & start", "Start only"} {
		t.Run(action, func(t *testing.T) {
			dir := t.TempDir()
			data, lock, err := profile.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			data.Settings.Language = "en"
			p := profile.Profile{ID: "real", Name: "saved", Host: loopIP, User: "tester", Port: 22}
			keep := profile.Mapping{ID: "keep", ProfileID: p.ID, Name: "keep", Kind: profile.SOCKS, ListenIP: loopIP, Port: 12345}
			data = data.With(p, false).WithMapping(keep, false)
			if err := data.Save(dir); err != nil {
				t.Fatal(err)
			}
			a := newApp(dir, "", data)
			w := ui.NewTester(a.mount, 1100, 720)
			defer w.Close()
			defer lock.Close()
			defer a.shutdown()
			w.Frame()
			reloadForwards(t, a, configHost+" DynamicForward 2345\n")
			r := a.sshConfigMappings[0]
			a.openMappings(r.ProfileID)
			w.Frame()
			jumpClick(t, w, "New mapping")
			w.Type("draft")
			for _, label := range []string{"Listen port", "Target port"} {
				if err := w.Focus(label); err != nil {
					t.Fatal(err)
				}
				w.Type("23456")
			}
			w.Frame()
			jumpClick(t, w, action)
			if !a.modal.Peek() || len(a.runs) != 0 || len(a.temporaryRules) != 0 || len(a.data.Mappings) != 1 {
				t.Error("virtual filter accepted or silently remapped")
			}
			if action == "Save only" {
				jumpClick(t, w, "Mapping owner")
				jumpClick(t, w, a.mappingProfile(p.ID))
				jumpClick(t, w, "Save only")
				if a.modal.Peek() || len(a.data.Mappings) != 2 || a.data.Mappings[1].ProfileID != p.ID {
					t.Fatal("explicit saved profile selection failed")
				}
			}
			if action == "Start only" {
				// Exercise the save-to-profile fallback even if the editor blocked the draft.
				temp := r
				temp.ID = "temporary"
				a.temporaryRules = []profile.Mapping{temp}
				a.storeMapping(temp, true)
				if len(a.temporaryRules) != 1 {
					t.Error("invalid promotion removed draft")
				}
			}
			a.shutdown()
			<-a.shutdownDone
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
			next, l, err := profile.Load(dir)
			if err != nil {
				t.Fatal("restart failed", err)
			}
			defer l.Close()
			if len(next.Profiles) != 1 || next.Profiles[0] != p || !slices.Equal(next.Mappings, a.data.Mappings) || next.Mappings[0] != keep {
				t.Fatal("saved configuration changed")
			}
		})
	}
}

func TestConfigRuleReadOnly(t *testing.T) {
	a, w := fixtureWindow(t)
	reloadForwards(t, a, configHost+" DynamicForward 2345\n")
	r := a.sshConfigMappings[0]
	a.autoMappings("")
	a.autoMappings(r.ProfileID)
	a.openMappings(r.ProfileID)
	w.Frame()
	jumpClick(t, w, "New mapping")
	if !w.HasText("New SSH connection") {
		t.Fatal("expected profile creation")
	}
	jumpClick(t, w, "Cancel")
	a.storeMapping(r, true)
	a.storeMapping(r, false)
	a.mappingEditor(r)
	a.deleteMapping(r)
	if a.modal.Peek() || len(a.runs)+len(a.temporaryRules)+len(a.data.Backup(profile.BackupParts{Mappings: true}).Mappings) != 0 {
		t.Fatal("virtual mutation or export")
	}
}

func TestConfigStaleConsent(t *testing.T) {
	for name, next := range map[string]string{"socks": configHost + " DynamicForward *:9090\n", "port": configHost + strings.Replace(exposed, "9090", "9091", 1), "target": configHost + strings.Replace(exposed, ":80", ":81", 1), "route": strings.Replace(configHost, "tester", "other", 1) + exposed, "recreated": configHost + exposed, "reorder": configHost + " RemoteForward *:9001 localhost:22\n" + exposed} {
		t.Run(name, func(t *testing.T) {
			a, w := fixtureWindow(t)
			a.ssh.Close()
			reloadForwards(t, a, configHost+exposed+" RemoteForward *:9001 localhost:22\n")
			r := a.sshConfigMappings[0]
			a.startMapping(r)
			w.Frame()
			jumpClick(t, w, "Cancel")
			if len(a.runs) > 0 || a.sshConfigMappings[0].Valid() {
				t.Fatal("canceled listener")
			}
			a.startMapping(r)
			w.Frame()
			if name == "recreated" {
				reloadForwards(t, a, "")
			}
			reloadForwards(t, a, next)
			jumpClick(t, w, "Allow listener")
			if a.sshConfigMappings[0].Valid() || len(a.runs) > 0 {
				t.Fatal("stale confirmation accepted")
			}
		})
	}
}

func TestConfigRouteRefresh(t *testing.T) {
	base := configHost + " ProxyJump gateway\n # label\n" + exposed + "Host gateway\n HostName 127.0.0.2\n"
	for _, pair := range [][2]string{{"127.0.0.1", "127.0.0.3"}, {"tester", "other"}, {"Port 1", "Port 2"}, {"ProxyJump gateway", "ProxyJump other"}, {"127.0.0.2", "127.0.0.4"}, {"label", "renamed"}, {"9090", "9091"}} {
		t.Run(pair[0], func(t *testing.T) {
			a, _ := fixtureWindow(t)
			reloadForwards(t, a, base)
			r := a.sshConfigMappings[0]
			r.ApprovedIP = r.ListenIP
			a.sshConfigMappings[0] = r
			canceled := false
			run := &mappingRun{rule: r, target: a.destination(a.sshConfigs[0]), live: &remote.Mapping{}, cancel: func() { canceled = true }}
			a.runs[r.ID] = run
			reloadForwards(t, a, strings.Replace(base, pair[0], pair[1], 1))
			want := pair[0] != "label"
			if canceled != want || run.stopping != want || a.runs[r.ID] != run || a.sshConfigMappings[0].Valid() {
				t.Fatal("wrong cancellation or premature release")
			}
		})
	}
}

func TestConfigLoopback(t *testing.T) {
	for _, directive := range []string{"LocalForward", "RemoteForward", "DynamicForward"} {
		t.Run(directive, func(t *testing.T) {
			a, w := fixtureWindow(t)
			p := loopbackFiles(t, a.dir)
			t.Cleanup(a.ssh.Close)
			peer := &mappingPeer{}
			p.forwarding.Store(peer)
			text := fmt.Sprintf("Host fixture\n HostName 127.0.0.1\n User tester\n IdentityFile %s\n Port %d\n %s %d", p.KeyPath, p.Port, directive, freePort(t))
			if directive != "DynamicForward" {
				text += " localhost:80"
			}
			reloadForwards(t, a, text)
			r := a.sshConfigMappings[0]
			a.startMapping(r)
			run := a.runs[r.ID]
			mappingWait(t, w, func() bool { return run.live.Listening.Load() })
			reloadForwards(t, a, text)
			if run.stopping {
				t.Fatal("unchanged listener stopped")
			}
			if directive == "RemoteForward" {
				reloadForwards(t, a, strings.Replace(text, "tester", "other", 1))
				if !run.stopping || a.runs[r.ID] != run {
					t.Fatal("lost stopping listener")
				}
				a.startMapping(a.sshConfigMappings[0])
				if a.runs[r.ID] != run {
					t.Fatal("restarted before cleanup")
				}
			} else {
				a.stopMapping(r.ID)
			}
			mappingWait(t, w, func() bool { return !run.running() })
			l, err := net.Listen("tcp4", r.Listen())
			if err != nil {
				t.Fatal(err)
			}
			l.Close()
			if directive == "RemoteForward" && peer.canceled.Load() != 1 {
				t.Fatal("remote cancellation missing")
			}
		})
	}
}

func TestConfigBatchRefresh(t *testing.T) {
	a, w := fixtureWindow(t)
	reloadForwards(t, a, configHost+exposed)
	r := a.sshConfigMappings[0]
	a.openMappings(r.ProfileID)
	w.Frame()
	row, ok := w.Find(r.Name)
	if !ok {
		t.Fatal("missing mapping")
	}
	w.ClickAt(ui.Point{X: row.X - 22, Y: row.Center().Y})
	w.Frame()
	jumpClick(t, w, "Start selected")
	if !a.modal.Peek() {
		t.Fatal("selection missing")
	}
	jumpClick(t, w, "Cancel")
	reloadForwards(t, a, configHost+" DynamicForward *:9090\n")
	w.Frame()
	jumpClick(t, w, "Start selected")
	if a.modal.Peek() || len(a.runs) > 0 {
		t.Fatal("replacement selected")
	}
}

func TestConfigSharedJumpRefresh(t *testing.T) {
	const hosts = `Host first
 User tester
 ProxyJump one@gate:2222
 DynamicForward 1080
Host second
 User tester
 ProxyJump two@gate:2223
 DynamicForward 1081
`
	for _, gate := range []string{"", "Host gate\n HostName 127.0.0.2\n User original\n Port 22\n"} {
		a, _ := fixtureWindow(t)
		reloadForwards(t, a, hosts+gate)
		if len(a.sshConfigs) != 3 || len(a.sshConfigMappings) != 2 {
			t.Fatal("unexpected visible hosts or forwards")
		}
		first, second := a.destination(a.sshConfigs[0]), a.destination(a.sshConfigs[1])
		if first.Jump.User != "one" || first.Jump.Port != 2222 || second.Jump.User != "two" || second.Jump.Port != 2223 {
			t.Error("shared ProxyJump override")
		}
		if gate != "" && (a.sshConfigs[2].User != "original" || a.sshConfigs[2].Port != 22 || first.Jump.Host != "127.0.0.2") {
			t.Error("jump alias mutated")
		}
		for i, target := range []remote.Target{first, second} {
			r := a.sshConfigMappings[i]
			a.runs[r.ID] = &mappingRun{rule: r, target: target, live: &remote.Mapping{}, cancel: func() {}}
		}
		reloadForwards(t, a, strings.Replace(hosts, "one@gate:2222", "three@gate:2224", 1)+gate)
		if !a.runs[a.sshConfigMappings[0].ID].stopping || a.runs[a.sshConfigMappings[1].ID].stopping {
			t.Error("wrong listener stopped after jump override edit")
		}
		reloadForwards(t, a, hosts[strings.Index(hosts, "Host second"):]+gate)
		if !a.currentRoute(second) || a.runs[a.sshConfigMappings[0].ID].stopping {
			t.Error("removing a sibling changed an unchanged route")
		}
	}
}

func TestConfigRemovedFilter(t *testing.T) {
	a, w := fixtureWindow(t)
	p := profile.Profile{ID: "real", Name: "saved", Host: loopIP, User: "tester", Port: 22}
	a.data = a.data.With(p, false).WithMapping(profile.Mapping{ID: "real-rule", ProfileID: p.ID, Name: "saved rule", Kind: profile.SOCKS, ListenIP: loopIP, Port: 12345}, false)
	reloadForwards(t, a, configHost+" DynamicForward 1080\n")
	a.openMappings(a.sshConfigs[0].ID)
	w.Frame()
	if w.HasText("saved rule") {
		t.Fatal("filter inactive")
	}
	reloadForwards(t, a, "")
	w.Frame()
	if a.current.Peek().mappingFilter.Peek() != "" || !w.HasText("saved rule") {
		t.Fatal("deleted host left invisible filter")
	}
}

func TestConfigDisabledJump(t *testing.T) {
	a, w := fixtureWindow(t)
	for _, directive := range []string{"ProxyJump=none", "ProxyJump none", "ProxyJump = NONE"} {
		text := configHost + directive + "\n DynamicForward 1080\nHost none\n HostName 127.0.0.5\nHost fixture\n ProxyJump gateway\n"
		reloadForwards(t, a, text)
		p := a.sshConfigs[0]
		if p.JumpID != "" || a.destination(p).Jump.ID != "" {
			t.Errorf("%s enabled a hop", directive)
		}
		a.cloneProfile(p)
		w.Frame()
		if w.HasText("ProxyJump removed. Direct is selected. Choose Jump host to pick a saved profile.") {
			t.Error("unexpected jump warning")
		}
		jumpClick(t, w, "Cancel")
	}
	text := configHost + " ProxyJump gate\n DynamicForward 1080\n"
	reloadForwards(t, a, text)
	r := a.sshConfigMappings[0]
	run := &mappingRun{rule: r, target: a.destination(a.sshConfigs[0]), live: &remote.Mapping{}, cancel: func() {}}
	a.runs[r.ID] = run
	reloadForwards(t, a, strings.Replace(text, "ProxyJump gate", "ProxyJump=none", 1))
	if !run.stopping || a.destination(a.sshConfigs[0]).Jump.ID != "" || len(a.sshConfigs) != 1 {
		t.Fatal("did not retire previous jump route")
	}
}

func TestConfigWildcardJump(t *testing.T) {
	const text = `Host first
 ProxyJump one@127.0.0.2:2222
 DynamicForward 1080
Host second
 ProxyJump two@127.0.0.2:2223
 DynamicForward 1081
Host third
 ProxyJump 127.0.0.9
 DynamicForward 1082
Host 127.0.0.* !127.0.0.9
 HostName 127.0.0.3
 User default
 Port 2022
Host 127.0.0.*
 HostName 127.0.0.6
`
	a, _ := fixtureWindow(t)
	reloadForwards(t, a, text)
	for i, r := range a.sshConfigMappings {
		target := a.destination(a.sshConfigs[i])
		if i < 2 && (target.Jump.Host != "127.0.0.3" || target.Jump.Port != 2222+i || target.Jump.User != []string{"one", "two"}[i]) || i == 2 && target.Jump.Host != "127.0.0.6" {
			t.Error("wrong wildcard hop", i)
		}
		a.runs[r.ID] = &mappingRun{rule: r, target: target, live: &remote.Mapping{}, cancel: func() {}}
	}
	reloadForwards(t, a, strings.Replace(text, "127.0.0.3", "127.0.0.4", 1))
	if len(a.sshConfigMappings) != 3 {
		t.Fatal("unexpected forwards")
	}
	for i, r := range a.sshConfigMappings {
		if a.runs[r.ID].stopping != (i < 2) {
			t.Error("wrong cancellation after wildcard hop change", i)
		}
	}
}
