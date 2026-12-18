package main

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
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
