package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/jacketzc/Hoptern/internal/profile"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type testVault struct {
	ref          string
	fail, hidden bool
	deleted      []string
}

func (v *testVault) Put(context.Context, string, string, string) (string, error) {
	v.ref = rand.Text()
	if v.fail {
		return "pending:" + v.ref, errors.New("fixture")
	}
	return v.ref, nil
}

func (v *testVault) Delete(_ context.Context, _, _, ref string) error {
	if v.hidden {
		return errors.New("pending")
	}
	v.deleted = append(v.deleted, ref)
	return nil
}

func TestCredentialCommit(t *testing.T) {
	dir := t.TempDir()
	d, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	p := profile.Profile{ID: "one", Name: "fixture", Host: "fixture.invalid", Port: 22, User: "test"}
	v := &testVault{}
	input := rand.Text()
	d, err = persist(d, d.With(p, false), dir, p.ID, input, v)
	if err != nil {
		t.Fatal(err)
	}
	old := v.ref
	data, err := os.ReadFile(filepath.Join(dir, "profiles.json"))
	if err != nil || strings.Contains(string(data), input) || !strings.Contains(string(data), old) {
		t.Fatal("incorrect serialized credential")
	}
	d, err = persist(d, d, dir, p.ID, input, v)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.deleted) != 0 || len(d.Retired) != 1 || d.Retired[0].Ref != old {
		t.Fatal("lost replacement")
	}
	d.Retired = cleanup(d, v)
	if !slices.Equal(v.deleted, []string{old}) {
		t.Fatal("wrong removal")
	}
	prior := d.Profiles[0].CredentialRef
	rollback, err := persist(d, d, filepath.Join(dir, "absent"), p.ID, input, v)
	if err == nil || rollback.Profiles[0].CredentialRef != prior || v.deleted[1] != v.ref {
		t.Fatal("rollback")
	}
	v.fail, v.hidden = true, true
	d, err = persist(d, d, dir, p.ID, input, v)
	if err == nil || len(d.Retired) != 1 || len(cleanup(d, v)) != 1 || d.Profiles[0].CredentialRef != prior {
		t.Fatal("lost pending create")
	}
	v.hidden = false
	if len(cleanup(d, v)) != 0 || v.deleted[2] != "pending:"+v.ref {
		t.Fatal("retry")
	}
}

func TestEffectiveSettings(t *testing.T) {
	p := profile.Profile{ID: "a", Host: "one.invalid", Port: 22, User: "t", JumpID: "b"}
	j := profile.Profile{ID: "b", Host: "two.invalid", Port: 22, User: "t"}
	d := profile.Data{Profiles: []profile.Profile{p, j}}
	orig := destination(d, p)
	j.AgentFingerprint = "agent"
	j.Auth = "agent"
	if destination(d.With(j, false), p) == orig {
		t.Fatal("jump change reused")
	}
	d.Settings.Algorithms[0] = "curve25519-sha256"
	if destination(d, p) == orig {
		t.Fatal("policy change reused")
	}
}

type delayedDelete struct {
	testVault
	entered, release chan struct{}
}

func (v *delayedDelete) Delete(_ context.Context, _, _, ref string) error {
	if len(v.deleted) > 0 {
		return errors.New("already deleted, pending status unknown")
	}
	close(v.entered)
	<-v.release
	v.deleted = append(v.deleted, ref)
	return nil
}

func TestDelayedCleanupCannotReappear(t *testing.T) {
	dir := t.TempDir()
	d, f, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Retired = []profile.Retired{{ID: "fixture", Binding: "bound", Ref: "pending:fixture"}}
	store := &delayedDelete{entered: make(chan struct{}), release: make(chan struct{})}
	a := &app{dir: dir, data: d, saves: make(chan writeRequest, 1), language: ui.NewSignal("en"), notice: ui.NewSignal(message{})}
	w := ui.NewTester(func() { a.c = ui.Current() }, 600, 400)
	defer w.Close()
	a.jobs.Go(func() { a.writeLoop(store) })
	a.saves <- writeRequest{data: d}
	select {
	case <-store.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("deletion not started")
	}
	d.Settings.Zoom = 125
	a.saves <- writeRequest{data: d}
	close(store.release)
	close(a.saves)
	a.jobs.Wait()
	w.Frame()
	f.Close()
	loaded, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if len(loaded.Retired) != 0 || len(a.data.Retired) != 0 || loaded.Settings.Zoom != 125 || len(store.deleted) != 1 {
		t.Fatal("stale cleanup queue on restart")
	}
}

func TestListIdentitiesKeepsSelection(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "hoptern-agent-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "socket")
	socket, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	t.Setenv("SSH_AUTH_SOCK", path)
	ring := agent.NewKeyring()
	var ids []string
	for range 2 {
		pub, priv, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = ring.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
			t.Fatal(err)
		}
		key, err := ssh.NewPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, ssh.FingerprintSHA256(key))
	}
	go func() {
		conn, err := socket.Accept()
		if err == nil {
			defer conn.Close()
			agent.ServeAgent(ring, conn)
		}
	}()
	a, w := fixtureWindow(t)
	p := profile.Profile{ID: "agent", Name: "fixture", Host: "fixture.invalid", Port: 22, User: "tester", Auth: "agent", AgentFingerprint: ids[1]}
	a.data = a.data.With(p, false)
	a.editor(p)
	w.Frame()
	if err := w.Click("List keys"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && !w.HasText("2 SSH Agent"); time.Sleep(4 * time.Millisecond) {
		w.Frame()
	}
	if !w.HasText("2 SSH Agent") {
		t.Fatal("missing identities")
	}
	if err := w.Click("Save"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if a.modal.Peek() || a.data.Profiles[0].AgentFingerprint != ids[1] {
		t.Fatal("list changed identity")
	}
}
