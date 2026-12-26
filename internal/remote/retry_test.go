package remote

import (
	"context"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestRetryStoredSecretPerHop(t *testing.T) {
	for _, jump := range []bool{true, false} {
		j, d, target, prompts := route(t)
		m := manager(t, t.TempDir())
		original := prompts.Secret
		var retried atomic.Bool
		prompts.Secret = func(ctx context.Context, e Endpoint, isJump bool) (string, error) {
			if isJump == jump && !retried.Load() {
				return rand.Text(), nil
			}
			return original(ctx, e, isJump)
		}
		prompts.RetrySecret = func(e Endpoint, isJump bool) bool {
			if isJump != jump || isJump != (e.ID == target.Jump.ID) || retried.Swap(true) {
				t.Error("unexpected retry")
				return false
			}
			return true
		}
		sh := openWith(t, m, target, prompts)
		echo(t, sh, "connected")
		sh.Close()
		if !retried.Load() || j.passwords.Load()+d.passwords.Load() != 3 ||
			(j.passwords.Load() == 2) != jump || d.sessions.Load() != 1 {
			t.Fatal("wrong number of attempts or replay of successful hop")
		}
	}
}

func TestRetryStoredSecretLimitAndTrust(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	var retries atomic.Int32
	prompts := withPassword(rand.Text())
	prompts.RetrySecret = func(Endpoint, bool) bool {
		retries.Add(1)
		return true
	}
	if err := m.Test(t.Context(), p.target, prompts); !errors.Is(err, errAuth) || retries.Load() != 1 || p.passwords.Load() != 2 {
		t.Fatal("manual failure retried or accepted")
	}
	p.rotate(t)
	if err := m.Test(t.Context(), p.target, prompts); !errors.Is(err, errChanged) || retries.Load() != 1 || p.passwords.Load() != 2 {
		t.Fatal("changed host key entered credential retry")
	}
}

func TestRetryStoredKeyPassphrase(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	pass := rand.Text()
	block, err := ssh.MarshalPrivateKeyWithPassphrase(p.identity, "", []byte(pass))
	if err != nil {
		t.Fatal(err)
	}
	target := p.target
	target.Auth = "key"
	target.KeyPath = filepath.Join(t.TempDir(), "synthetic-key")
	if err := os.WriteFile(target.KeyPath, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	var retried atomic.Bool
	prompts := Prompts{Trust: accept, Secret: func(context.Context, Endpoint, bool) (string, error) {
		if retried.Load() {
			return pass, nil
		}
		return rand.Text(), nil
	}, RetrySecret: func(e Endpoint, jump bool) bool {
		return !jump && e == target.endpoint() && !retried.Swap(true)
	}}
	sh := openWith(t, m, target, prompts)
	echo(t, sh, "connected")
	if !retried.Load() || p.passwords.Load() != 0 {
		t.Fatal("key retry changed authentication method")
	}
}
