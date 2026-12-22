package credential

import (
	"context"
	"crypto/rand"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestRefuseInvalidAndUnavailable(t *testing.T) {
	// A missing entry point exercises the error path without touching
	// Credential Manager or inheriting any logon-session state.
	missing := windows.NewLazySystemDLL("advapi32.dll").NewProc("HopternMissingProcedure")
	s := &Store{read: missing, write: missing, delete: missing, free: missing}
	binding, ref, secret := newReference(), newReference(), rand.Text()
	ctx := t.Context()
	for _, bad := range []string{"", "invalid", strings.Repeat("g", 64), pendingPrefix + ref} {
		if got, err := s.Put(ctx, "A", bad, secret); err != ErrInvalid || got != "" {
			t.Fatal("invalid binding", err)
		}
		if got, err := s.Get(ctx, "A", binding, bad); err != ErrInvalid || got != "" {
			t.Fatal("invalid reference", err)
		}
	}
	if err := s.Delete(ctx, "", binding, ref); err != ErrInvalid {
		t.Fatal("empty profile", err)
	}
	if got, err := s.Put(ctx, "A", binding, strings.Repeat("x", maxCredentialBlob+1)); err != ErrInvalid || got != "" {
		t.Fatal("oversize credential", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer stop()
	for _, tc := range []struct {
		ctx  context.Context
		want error
	}{{ctx, ErrUnavailable}, {canceled, context.Canceled}, {expired, context.DeadlineExceeded}} {
		if got, err := s.Put(tc.ctx, "A", binding, secret); err != tc.want || got != "" {
			t.Fatal("write", err)
		}
		if got, err := s.Get(tc.ctx, "A", binding, ref); err != tc.want || got != "" {
			t.Fatal("read", err)
		}
		if err := s.Delete(tc.ctx, "A", binding, ref); err != tc.want {
			t.Fatal("delete", err)
		}
	}
}

func TestUnconfirmedWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	ref := newReference()
	got, err := invoke(ctx, pendingPrefix+ref, func() (string, error) {
		cancel()
		<-release
		return ref, nil
	})
	if err != context.Canceled || got != pendingPrefix+ref {
		t.Fatal("lost cleanup reference", err)
	}
	if _, err := New().Get(t.Context(), "A", newReference(), got); err != ErrInvalid {
		t.Fatal("cleanup reference readable", err)
	}
}

func TestWindowsCredentialManager(t *testing.T) {
	if os.Getenv("HOPTERN_TEST_KEYRING") != "1" {
		t.Skip("set HOPTERN_TEST_KEYRING=1 to exercise disposable WinCred items")
	}
	s := New()
	ctx := t.Context()
	id, binding, secret := rand.Text(), newReference(), "口令\x00"+rand.Text()
	put := func(value string) string {
		t.Helper()
		ref, err := s.Put(ctx, id, binding, value)
		if ref != "" {
			t.Cleanup(func() {
				if err := s.Delete(context.Background(), id, binding, ref); err != nil {
					t.Error("cleanup", err)
				}
			})
		}
		if err != nil || !validHex(ref) {
			t.Fatal("save", err)
		}
		return ref
	}
	first := put(secret)
	second := put(rand.Text())
	if first == second {
		t.Fatal("reused credential reference")
	}
	if got, err := New().Get(ctx, id, binding, first); err != nil || got != secret {
		t.Fatal("read previous version", err)
	}
	if got, err := s.Get(ctx, id, newReference(), first); err != ErrNotFound || got != "" {
		t.Fatal("cross-binding read", err)
	}
	if err := s.Delete(ctx, rand.Text(), binding, first); err != nil {
		t.Fatal("unrelated deletion", err)
	}
	if err := s.Delete(ctx, id, binding, pendingPrefix+first); err != nil {
		t.Fatal("delete", err)
	}
	if got, err := s.Get(ctx, id, binding, first); err != ErrNotFound || got != "" {
		t.Fatal("deleted item visible", err)
	}
	if err := s.Delete(ctx, id, binding, pendingPrefix+first); err != ErrCleanupPending {
		t.Fatal("unconfirmed deletion discarded", err)
	}
	if _, err := s.Get(ctx, id, binding, second); err != nil {
		t.Fatal("wrong item deleted", err)
	}
}
