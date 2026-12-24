package update

import (
	"net/http"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestLockedCacheRetry(t *testing.T) {
	data, cache := t.TempDir(), t.TempDir()
	c := New(data, cache, "1.0.0", true)
	calls := 0
	c.transport = roundTrip(func(*http.Request) (*http.Response, error) { calls++; return response(200, payload), nil })
	r := testRelease()
	path, err := c.Download(t.Context(), r, Installed, nil)
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Download(t.Context(), r, Installed, nil)
	windows.CloseHandle(h)
	if err != ErrCache || got != "" || calls != 1 {
		t.Fatal("locked package was replaced", err, calls)
	}
	if got, err = c.Download(t.Context(), r, Installed, nil); err != nil || got != path || calls != 1 {
		t.Fatal("lost cache receipt", err, calls)
	}
	New(data, cache, r.Version(), true).Cleanup()
	if _, err = os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("owned package survived upgrade", err)
	}
}

func TestLockedPendingCacheRetry(t *testing.T) {
	data, cache := t.TempDir(), t.TempDir()
	c := New(data, cache, "1.0.0", true)
	r := testRelease()
	name := r.Name(Portable)
	e, dir, err := c.reserve(r.Version())
	if err != nil {
		t.Fatal(err)
	}
	f, err := stagePackage(dir, name)
	dir.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	e.Pending, e.FileID = true, cacheIdentity(f)
	if err = c.saveIndex(cacheIndex{name: e}); err != nil {
		t.Fatal(err)
	}
	next := New(data, cache, "1.0.0", true)
	next.transport = roundTrip(func(*http.Request) (*http.Response, error) { return response(200, payload), nil })
	next.Cleanup()
	if path, err := next.Download(t.Context(), r, Portable, nil); err != ErrCache || path != "" {
		t.Fatal("lost locked partial receipt", err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = next.Download(t.Context(), r, Portable, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(f.Name()); !os.IsNotExist(err) {
		t.Fatal("unlocked partial left behind", err)
	}
}
