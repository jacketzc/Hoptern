package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/credential"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"golang.org/x/crypto/ssh"
)

// All identities, keys, listeners and storage roots belong to this test.
func TestImportWindowsVaultLoopback(t *testing.T) {
	if os.Getenv("HOPTERN_TEST_KEYRING") != "1" {
		t.Skip("requires disposable native vault entries")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir, root := t.TempDir(), t.TempDir()
	password, phrase := rand.Text(), rand.Text()
	public, private, err := ed25519.GenerateKey(nil)
	check(err)
	key, err := ssh.NewPublicKey(public)
	check(err)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte(phrase))
	check(err)
	raw := pem.EncodeToMemory(block)
	_, host, err := ed25519.GenerateKey(nil)
	check(err)
	signer, err := ssh.NewSignerFromKey(host)
	check(err)
	rejected := errors.New("rejected")
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, b []byte) (*ssh.Permissions, error) {
			if c.User() == "password" && string(b) == password {
				return nil, nil
			}
			return nil, rejected
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == "key" && bytes.Equal(key.Marshal(), k.Marshal()) {
				return nil, nil
			}
			return nil, rejected
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	check(err)
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(10 * time.Second))
				peer, _, _, err := ssh.NewServerConn(c, cfg)
				if err == nil {
					defer peer.Close()
					peer.Wait()
				}
			})
		}
	})
	defer func() { ln.Close(); wg.Wait() }()
	data := profile.Data{Version: 2}
	for _, method := range []string{"password", "key"} {
		p := profile.Profile{ID: method, Name: method, Auth: method, User: method, Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port}
		if method == "key" {
			// The archive contains the key. Its old path is not absolute on Windows.
			p.KeyPath = "/keys/absent"
		}
		data = data.With(p, false)
	}
	kid := archive.KeyID(raw)
	payload := archive.Payload{Backup: data.Backup(profile.BackupParts{Profiles: true}), Auth: map[string]archive.Secret{
		"password": {Password: password}, "key": {KeyID: kid, Passphrase: phrase},
	}, Keys: map[string][]byte{kid: raw}}
	pass := rand.Text()
	ciphertext, err := archive.Encode(payload, pass)
	check(err)
	path := filepath.Join(t.TempDir(), "test.hoptern")
	check(saveEncrypted(path, ciphertext, dir, root))
	ciphertext, err = readBounded(path, archive.Limit)
	check(err)
	decoded, err := archive.Decode(ciphertext, pass)
	check(err)
	view := newImportView(importSource{Payload: decoded})
	b, err := view.snapshot().selection()
	check(err)
	plan, err := b.Plan(profile.Data{}, profile.Skip)
	check(err)
	secrets, keys := view.request().resolve(plan, profile.Data{})
	var j restoreJournal
	vault := credential.New()
	saved, err := j.commit(writeRequest{data: plan.Data, keys: keys, secrets: secrets}, dir, root, vault)
	check(err)
	for _, p := range saved.Profiles {
		defer func() { check(vault.Delete(context.Background(), p.ID, p.Binding, p.CredentialRef)) }()
	}
	contents, err := os.ReadFile(filepath.Join(dir, "profiles.json"))
	check(err)
	if bytes.Contains(contents, []byte(password)) || bytes.Contains(contents, []byte(phrase)) {
		t.Fatal("secret in config")
	}
	if len(saved.Profiles) != 2 || len(j.Keys) != 1 {
		t.Fatal("restore incomplete")
	}
	for _, p := range saved.Profiles {
		if p.Binding != saved.Binding(p) || p.ID == p.User {
			t.Fatal("missing new binding")
		}
		if p.Method() == "key" {
			if filepath.Dir(p.KeyPath) != filepath.Join(root, "keys") {
				t.Fatal("expected a managed Windows key path")
			}
			restored, err := os.ReadFile(p.KeyPath)
			check(err)
			if !bytes.Equal(raw, restored) {
				t.Fatal("managed key bytes changed")
			}
		}
		m := remote.New(t.TempDir())
		defer m.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		target := destination(saved, p)
		if m.Test(ctx, target, remote.Prompts{}) == nil {
			t.Fatal("inherited host trust")
		}
		trusted := false
		check(m.Test(ctx, target, remote.Prompts{
			Trust: func(_ context.Context, _, fp string) bool {
				trusted = fp == ssh.FingerprintSHA256(signer.PublicKey())
				return trusted
			},
			Secret: func(ctx context.Context, e remote.Endpoint, _ bool) (string, error) {
				return vault.Get(ctx, e.ID, p.Binding, e.CredentialRef)
			},
		}))
		cancel()
		if !trusted {
			t.Fatal("missing host verification")
		}
	}
}
