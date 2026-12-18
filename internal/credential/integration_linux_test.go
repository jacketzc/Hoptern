package credential

import (
	"bytes"
	"context"
	"crypto/rand"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func isolatedHome(t *testing.T) string {
	t.Helper()
	if os.Getenv("HOPTERN_TEST_KEYRING") != "1" {
		t.Skip("set HOPTERN_TEST_KEYRING=1 to launch isolated D-Bus fixtures")
	}
	// Keep socket paths short even with a deeply nested GOTMPDIR.
	dir, err := os.MkdirTemp("/tmp", "hoptern-b2-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir+"/config")
	return dir
}

// Start an empty bus with no service activation directories. Neither daemon
// inherits desktop environment variables or has a route to the system bus.
func privateBus(t *testing.T) (*dbus.Conn, []string) {
	t.Helper()
	dir := isolatedHome(t)
	address := "unix:path=" + dbus.EscapeBusAddressValue(filepath.Join(dir, "bus"))
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	env := []string{
		"PATH=/usr/bin:/bin", "HOME=" + dir, "XDG_RUNTIME_DIR=" + dir,
		"XDG_DATA_HOME=" + dir + "/data", "XDG_CONFIG_HOME=" + dir + "/config",
		"XDG_CACHE_HOME=" + dir + "/cache", "TMPDIR=" + dir,
		"DBUS_SESSION_BUS_ADDRESS=" + address, "DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + dir + "/missing",
	}
	config := `<busconfig><type>session</type><listen>` + address + `</listen>
	<auth>EXTERNAL</auth><policy context="default"><allow send_destination="*"/>
	<allow receive_sender="*"/><allow own="*"/></policy></busconfig>`
	file := filepath.Join(dir, "bus.conf")
	if err := os.WriteFile(file, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	startDaemon(t, env, "", "dbus-daemon", "--nofork", "--config-file="+file)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		conn, err := dbus.Connect(address)
		if err == nil {
			t.Cleanup(func() { conn.Close() })
			return conn, env
		}
	}
	t.Fatal("private bus did not start")
	return nil, nil
}

func startDaemon(t *testing.T, env []string, input, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(input)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
}

var bindingA = strings.Repeat("a", 64)
var bindingB = strings.Repeat("b", 64)

func TestB2GNOME(t *testing.T) {
	bus, env := privateBus(t)
	ctx := t.Context()
	s := New()
	first, second := rand.Text(), rand.Text()
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	if ref, err := s.Put(ctx, "A", bindingA, first); err != ErrUnavailable || ref != "" {
		t.Fatal("missing service", err)
	}
	startDaemon(t, env, rand.Text(), "gnome-keyring-daemon", "--foreground", "--unlock", "--components=secrets")
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		var ready bool
		err := bus.BusObject().CallWithContext(wait, "org.freedesktop.DBus.NameHasOwner", 0, service).Store(&ready)
		if err != nil {
			t.Fatal("isolated GNOME Keyring did not start")
		}
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	put := func(id, secret string) string {
		t.Helper()
		ref, err := s.Put(ctx, id, bindingA, secret)
		if err != nil || !validHex(ref) {
			t.Fatal("save", err)
		}
		return ref
	}
	check := func(id, binding, ref, want string, wantErr error) {
		t.Helper()
		got, err := New().Get(ctx, id, binding, ref)
		if err != wantErr || got != want {
			t.Fatal("read mismatch", err)
		}
	}
	remove := func(id, binding, ref string) {
		t.Helper()
		if err := s.Delete(ctx, id, binding, ref); err != nil {
			t.Fatal("delete", err)
		}
	}
	old := put("A", first)
	check("A", bindingA, old, first, nil)
	check("A", bindingB, old, "", ErrNotFound)
	check("B", bindingA, old, "", ErrNotFound)
	remove("B", bindingA, old)
	remove("A", bindingB, old)
	other := put("B", first)
	fresh := put("A", second)
	if fresh == old || fresh == other || old == other {
		t.Fatal("reference reused")
	}
	check("A", bindingA, old, first, nil)
	check("A", bindingA, fresh, second, nil)
	remove("A", bindingA, old)
	remove("A", bindingA, old)
	check("A", bindingA, old, "", ErrNotFound)
	check("A", bindingA, fresh, second, nil)
	remove("A", bindingA, fresh)
	check("A", bindingA, fresh, "", ErrNotFound)
	check("B", bindingA, other, first, nil)

	obj := bus.Object(service, root)
	var collection, prompt dbus.ObjectPath
	var locked []dbus.ObjectPath
	if obj.Call("org.freedesktop.Secret.Service.ReadAlias", 0, "default").Store(&collection) != nil ||
		obj.Call("org.freedesktop.Secret.Service.Lock", 0, []dbus.ObjectPath{collection}).Store(&locked, &prompt) != nil || len(locked) != 1 {
		t.Fatal("could not lock isolated collection")
	}
	check("B", bindingA, other, "", ErrLocked)
	if err := s.Delete(ctx, "B", bindingA, other); err != ErrLocked {
		t.Fatal("locked delete", err)
	}
	if _, err := s.Put(ctx, "B", bindingA, second); err != ErrLocked {
		t.Fatal("locked save", err)
	}

	// Inspect the isolated home (including the on-disk keyring) and Go log.
	containsSecret := func(data []byte) bool {
		return bytes.Contains(data, []byte(first)) || bytes.Contains(data, []byte(second))
	}
	err := filepath.WalkDir(os.Getenv("HOME"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if containsSecret(data) {
			t.Error("plaintext in isolated home")
		}
		return err
	})
	if err != nil || containsSecret(logs.Bytes()) {
		t.Fatal("isolated file or log check failed", err)
	}
}
