package credential

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestRefuseInvalidAndUnavailable(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	s := New()
	ctx := t.Context()
	for _, bad := range []string{"", "sha256", strings.Repeat("g", 64)} {
		if _, err := s.Put(ctx, "A", bad, rand.Text()); err != ErrInvalid {
			t.Fatal("invalid binding", err)
		}
		if _, err := s.Get(ctx, "A", bindingA, bad); err != ErrInvalid {
			t.Fatal("invalid reference", err)
		}
		if err := s.Delete(ctx, "", bindingA, bindingB); err != ErrInvalid {
			t.Fatal("invalid profile", err)
		}
	}
	for _, addr := range []string{"", "autolaunch:", "tcp:host=invalid", "unix:path=%00", "unix:path=/missing;autolaunch:"} {
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)
		if _, err := s.Put(ctx, "A", bindingA, rand.Text()); err != ErrUnavailable {
			t.Fatal("unexpected transport", err)
		}
	}
	canceled, cancel := context.WithCancelCause(ctx)
	cancel(errors.New(rand.Text()))
	expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer stop()
	for _, tc := range []struct {
		ctx  context.Context
		want error
	}{{ctx, ErrUnavailable}, {canceled, context.Canceled}, {expired, context.DeadlineExceeded}} {
		if ref, err := s.Put(tc.ctx, "A", bindingA, rand.Text()); ref != "" || err != tc.want {
			t.Fatal("save", err)
		}
		if got, err := s.Get(tc.ctx, "A", bindingA, bindingB); got != "" || err != tc.want {
			t.Fatal("read", err)
		}
		if err := s.Delete(tc.ctx, "A", bindingA, bindingB); err != tc.want {
			t.Fatal("delete", err)
		}
	}
}

func TestSession(t *testing.T) {
	block, err := aes.NewCipher(make([]byte, 16))
	if err != nil {
		t.Fatal(err)
	}
	s := session{"/test", block}
	for _, text := range []string{"", rand.Text(), strings.Repeat("x", 16), "口令\x00\n"} {
		v := s.encrypt(text)
		if bytes.Equal(v.IV, s.encrypt(text).IV) {
			t.Fatal("IV reused")
		}
		if got, err := s.decrypt(v); err != nil || got != text {
			t.Fatal("round trip", err)
		}
	}
	bad := s.encrypt("")
	bad.IV[0] ^= 1
	for _, v := range []wireSecret{bad, {}, {Session: "/other", IV: bad.IV, Value: bad.Value}, {Session: s.path, IV: bad.IV, Value: []byte{1}}} {
		if got, err := s.decrypt(v); err == nil || got != "" {
			t.Fatal("malformed response accepted")
		}
	}
}

const testItem = root + "/collection/test/1"

type createFixture struct {
	current                          atomic.Pointer[map[string]string]
	deny, duplicate, changed, hidden atomic.Bool
	searches, deletes                atomic.Int32
}

func (f *createFixture) serve(t *testing.T, secret string, create func(map[string]string) (dbus.ObjectPath, dbus.ObjectPath, *dbus.Error)) {
	t.Helper()
	bus, _ := privateBus(t)
	const collection = root + "/collection/test"
	const item = testItem
	const props = "org.freedesktop.DBus.Properties"
	export := func(path dbus.ObjectPath, iface string, methods map[string]any) {
		t.Helper()
		if err := bus.ExportMethodTable(methods, path, iface); err != nil {
			t.Fatal(err)
		}
	}
	export(root, "org.freedesktop.Secret.Service", map[string]any{
		"ReadAlias": func(string) (dbus.ObjectPath, *dbus.Error) { return collection, nil },
		"OpenSession": func(name string, _ dbus.Variant) (dbus.Variant, dbus.ObjectPath, *dbus.Error) {
			if name != algorithm {
				t.Error("unexpected session algorithm")
			}
			return dbus.MakeVariant([]byte{4}), "/session", nil
		},
		"SearchItems": func(attrs map[string]string) ([]dbus.ObjectPath, []dbus.ObjectPath, *dbus.Error) {
			f.searches.Add(1)
			if p := f.current.Load(); f.hidden.Load() || p == nil || !maps.Equal(attrs, *p) {
				return nil, nil, nil
			}
			if f.duplicate.Load() {
				return []dbus.ObjectPath{item, item}, nil, nil
			}
			return []dbus.ObjectPath{item}, nil, nil
		},
	})
	export(collection, props, map[string]any{
		"Get": func(string, string) (dbus.Variant, *dbus.Error) { return dbus.MakeVariant(false), nil },
	})
	export(collection, collectionInterface, map[string]any{
		"CreateItem": func(fields map[string]dbus.Variant, v wireSecret, replace bool) (dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
			attrs, ok := fields[itemInterface+".Attributes"].Value().(map[string]string)
			meta, err := json.Marshal(attrs)
			if !ok || replace || err != nil || bytes.Contains(meta, []byte(secret)) || bytes.Contains(v.Value, []byte(secret)) || fields[itemInterface+".Label"].Value() != "Hoptern SSH" {
				t.Error("unsafe create request")
			}
			return create(attrs)
		},
	})
	export(item, props, map[string]any{
		"Get": func(string, string) (dbus.Variant, *dbus.Error) {
			if f.hidden.Load() {
				return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.AccessDenied", []any{secret})
			}
			attrs := maps.Clone(*f.current.Load())
			if f.changed.Load() {
				attrs["binding"] = bindingB
			}
			return dbus.MakeVariant(attrs), nil
		},
	})
	export(item, itemInterface, map[string]any{
		"Delete": func() (dbus.ObjectPath, *dbus.Error) {
			f.deletes.Add(1)
			if f.deny.Load() {
				return "/", dbus.NewError("org.freedesktop.Secret.Error.IsLocked", []any{secret})
			}
			f.current.Store(nil)
			return "/", nil
		},
	})
	if _, err := bus.RequestName(service, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
}

// This substitute persists the attributes, then fails the create reply.
func TestB2FailedCreate(t *testing.T) {
	var f createFixture
	secret := rand.Text()
	var interrupt atomic.Bool
	canceled, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.serve(t, secret, func(attrs map[string]string) (dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
		f.current.Store(&attrs)
		if interrupt.Load() {
			cancel()
		}
		return "/", "/", dbus.NewError("org.freedesktop.Secret.Error.Failed", []any{secret})
	})
	s, ctx := New(), t.Context()
	if ref, err := s.Put(ctx, "A", bindingA, secret); err != ErrUnavailable || ref != "" || f.current.Load() != nil || f.deletes.Load() != 1 {
		t.Fatal("failed create not rolled back")
	}
	f.deny.Store(true)
	ref, err := s.Put(ctx, "A", bindingA, secret)
	if err != ErrUnavailable || ref == "" || f.current.Load() == nil || f.deletes.Load() != 2 {
		t.Fatal("lost retry reference")
	}
	if got, err := s.Get(ctx, "A", bindingA, ref); err != ErrInvalid || got != "" {
		t.Fatal("cleanup reference accepted for reading")
	}
	itemRef := (*f.current.Load())["reference"]
	if !validHex(itemRef) {
		t.Fatal("invalid item reference")
	}
	f.deny.Store(false)
	for _, flag := range []*atomic.Bool{&f.changed, &f.duplicate} {
		flag.Store(true)
		if err := s.Delete(ctx, "A", bindingA, ref); err != ErrMismatch || f.deletes.Load() != 2 {
			t.Fatal("unsafe deletion")
		}
		if got, err := s.Get(ctx, "A", bindingA, itemRef); err != ErrMismatch || got != "" {
			t.Fatal("unsafe read")
		}
		flag.Store(false)
	}
	if err := s.Delete(ctx, "A", bindingA, ref); err != nil || f.current.Load() != nil || f.deletes.Load() != 3 {
		t.Fatal("orphan retry failed")
	}
	interrupt.Store(true)
	if ref, err := s.Put(canceled, "A", bindingA, secret); err != context.Canceled || ref != "" || f.current.Load() != nil || f.deletes.Load() != 4 {
		t.Fatal("canceled create not rolled back")
	}
}

func TestB2DeniedBeforeCreate(t *testing.T) {
	var f createFixture
	secret := rand.Text()
	f.serve(t, secret, func(map[string]string) (dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
		return "/", "/", dbus.NewError("org.freedesktop.Secret.Error.IsLocked", []any{secret})
	})
	if ref, err := New().Put(t.Context(), "A", bindingA, secret); err != ErrLocked || ref != "" {
		t.Fatal("rejected creation left a spurious cleanup reference")
	}
}

func TestB2DeniedAfterCreate(t *testing.T) {
	var f createFixture
	secret := rand.Text()
	f.serve(t, secret, func(attrs map[string]string) (dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
		f.current.Store(&attrs)
		f.hidden.Store(true)
		return testItem, "/", nil
	})
	ctx := t.Context()
	ref, err := New().Put(ctx, "A", bindingA, secret)
	if err != ErrLocked || ref == "" || f.current.Load() == nil || f.searches.Load() != 1 {
		t.Fatal("lost reference after verification was denied")
	}
	if err := New().Delete(ctx, "A", bindingA, ref); err != ErrCleanupPending {
		t.Fatal("hidden item reported as removed")
	}
	f.hidden.Store(false)
	if err := New().Delete(ctx, "A", bindingB, ref); err != ErrCleanupPending || f.deletes.Load() != 0 {
		t.Fatal("cleanup crossed identity bindings")
	}
	if err := New().Delete(ctx, "A", bindingA, ref); err != nil || f.current.Load() != nil || f.deletes.Load() != 1 {
		t.Fatal("visible item not recovered")
	}
}

func TestB2LateCreate(t *testing.T) {
	var f createFixture
	secret := rand.Text()
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	release, created := make(chan struct{}), make(chan struct{})
	f.serve(t, secret, func(attrs map[string]string) (dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
		// Hold creation until both rollback and the caller's retry have missed.
		cancel()
		select {
		case <-release:
			f.current.Store(&attrs)
			close(created)
		case <-ctx.Done():
		}
		return testItem, "/", nil
	})
	ref, err := New().Put(canceled, "A", bindingA, secret)
	if err != context.Canceled || ref == "" {
		t.Fatal("missing late-create reference")
	}
	if err := New().Delete(ctx, "A", bindingA, ref); err != ErrCleanupPending || f.searches.Load() != 2 {
		t.Error("in-flight create reported as removed")
	}
	close(release)
	select {
	case <-created:
	case <-time.After(2 * time.Second):
		t.Fatal("create did not finish")
	}
	if err := New().Delete(ctx, "A", bindingA, ref); err != nil || f.current.Load() != nil || f.deletes.Load() != 1 {
		t.Fatal("late item not recovered")
	}
}

// A connected but silent bus must not leave Auth waiting indefinitely.
func TestB2StalledBus(t *testing.T) {
	path := isolatedHome(t) + "/silent"
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+path)
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	start := time.Now()
	if _, err := New().Get(ctx, "A", bindingA, bindingB); err != context.DeadlineExceeded || time.Since(start) > time.Second {
		t.Fatal("stalled bus exceeded deadline", err)
	}
}
