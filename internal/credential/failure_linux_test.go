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

// This substitute persists the attributes, then fails the create reply.
// It never receives the plaintext in the CreateItem message.
func TestB2FailedCreate(t *testing.T) {
	bus, _ := privateBus(t)
	const collection = root + "/collection/test"
	const item = collection + "/1"
	const props = "org.freedesktop.DBus.Properties"
	secret := rand.Text()
	var current atomic.Pointer[map[string]string]
	var deny, duplicate, changed, interrupt atomic.Bool
	canceled, cancel := context.WithCancel(t.Context())
	defer cancel()
	var deletes atomic.Int32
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
			if p := current.Load(); p == nil || !maps.Equal(attrs, *p) {
				return nil, nil, nil
			}
			if duplicate.Load() {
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
			current.Store(&attrs)
			if interrupt.Load() {
				cancel()
			}
			return "/", "/", dbus.NewError("org.freedesktop.Secret.Error.Failed", []any{secret})
		},
	})
	export(item, props, map[string]any{
		"Get": func(string, string) (dbus.Variant, *dbus.Error) {
			attrs := maps.Clone(*current.Load())
			if changed.Load() {
				attrs["binding"] = bindingB
			}
			return dbus.MakeVariant(attrs), nil
		},
	})
	export(item, itemInterface, map[string]any{
		"Delete": func() (dbus.ObjectPath, *dbus.Error) {
			deletes.Add(1)
			if deny.Load() {
				return "/", dbus.NewError("org.freedesktop.Secret.Error.IsLocked", []any{secret})
			}
			current.Store(nil)
			return "/", nil
		},
	})
	if _, err := bus.RequestName(service, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	s, ctx := New(), t.Context()
	if ref, err := s.Put(ctx, "A", bindingA, secret); err != ErrUnavailable || ref != "" || current.Load() != nil || deletes.Load() != 1 {
		t.Fatal("failed create not rolled back")
	}
	deny.Store(true)
	ref, err := s.Put(ctx, "A", bindingA, secret)
	if err != ErrUnavailable || !validHex(ref) || current.Load() == nil || deletes.Load() != 2 {
		t.Fatal("lost retry reference")
	}
	deny.Store(false)
	for _, flag := range []*atomic.Bool{&changed, &duplicate} {
		flag.Store(true)
		if err := s.Delete(ctx, "A", bindingA, ref); err != ErrMismatch || deletes.Load() != 2 {
			t.Fatal("unsafe deletion")
		}
		if got, err := s.Get(ctx, "A", bindingA, ref); err != ErrMismatch || got != "" {
			t.Fatal("unsafe read")
		}
		flag.Store(false)
	}
	if err := s.Delete(ctx, "A", bindingA, ref); err != nil || current.Load() != nil || deletes.Load() != 3 {
		t.Fatal("orphan retry failed")
	}
	interrupt.Store(true)
	if ref, err := s.Put(canceled, "A", bindingA, secret); err != context.Canceled || ref != "" || current.Load() != nil || deletes.Load() != 4 {
		t.Fatal("canceled create not rolled back")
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
