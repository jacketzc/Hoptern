package update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const payload = "synthetic bytes"

func testAsset(name, body string) asset {
	return asset{Name: name, State: "uploaded", Size: int64(len(body)), Digest: "sha256:" + hashText([]byte(body)), URL: project + "/releases/download/v2.0.0/" + name}
}

func testRelease() *Release {
	r := &Release{tag: "v2.0.0"}
	r.assets = []asset{testAsset(r.Name(Portable), payload), testAsset(r.Name(Installed), payload)}
	return r
}

func TestRejectWrongAssets(t *testing.T) {
	for _, mutate := range []func(*asset){
		func(a *asset) { a.Name = strings.ToUpper(a.Name) },
		func(a *asset) { a.Name += "/x" },
		func(a *asset) { a.State = "new" },
		func(a *asset) { a.URL = strings.Replace(a.URL, "v2.0.0", "v2.0.1", 1) },
		func(a *asset) { a.URL = project + "/actions/artifacts/1" },
		func(a *asset) { a.URL += "?signed" },
		func(a *asset) { a.URL = strings.Replace(a.URL, "github.com", "github.com.invalid", 1) },
		func(a *asset) { a.Size = 0 },
	} {
		r := testRelease()
		mutate(&r.assets[0])
		if _, err := r.Package(Portable); err == nil {
			t.Fatal("wrong package")
		}
		if _, err := r.Package(Installed); err != nil {
			t.Fatal(err)
		}
	}
	r := testRelease()
	r.assets = append(r.assets, r.assets[0])
	if _, err := r.Package(Portable); err == nil {
		t.Fatal("duplicate")
	}
}

func TestVerifiedDownload(t *testing.T) {
	digest := hashText([]byte(payload))
	for _, tc := range []struct {
		test string
		want error
	}{
		{"direct", nil}, {"redirect", nil}, {"both", nil}, {"sums", nil},
		{"conflict", ErrChecksum}, {"malformed", ErrChecksum}, {"wrong-name", ErrChecksum},
		{"duplicate", ErrChecksum}, {"missing", ErrChecksum}, {"short", ErrLength}, {"long", ErrLength},
		{"body", ErrChecksum}, {"manifest", ErrChecksum}, {"signature", ErrNetwork},
		{"foreign", ErrSource}, {"downgrade", ErrSource}, {"userinfo", ErrSource}, {"port", ErrSource},
	} {
		t.Run(tc.test, func(t *testing.T) {
			dir := t.TempDir()
			c := New(dir, dir, "1.0.0", true)
			r := testRelease()
			a := &r.assets[0]
			line := digest + "  " + a.Name + "\n"
			target := "https://release-assets.githubusercontent.com/path?private=secret"
			switch tc.test {
			case "missing", "sums":
				a.Digest = ""
			case "malformed":
				a.Digest = "sha256:no"
			case "conflict":
				line = strings.Repeat("0", 64) + line[64:]
			case "wrong-name":
				line = digest + "  ./" + a.Name + "\n"
				a.Digest = ""
			case "duplicate":
				line += line
			case "foreign":
				target = "https://objects.githubusercontent.com.evil.invalid/path"
			case "downgrade":
				target = "http://objects.githubusercontent.com/path"
			case "userinfo":
				target = "https://name@objects.githubusercontent.com/path"
			case "port":
				target = "https://objects.githubusercontent.com:1234/path"
			}
			switch tc.test {
			case "both", "sums", "conflict", "wrong-name", "duplicate", "manifest":
				r.assets = append(r.assets, testAsset(sums, line))
			}
			c.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.Method != "GET" || req.Header.Get("Referer") != "" || req.Header.Get("Authorization") != "" {
					t.Fatal("unexpected request")
				}
				switch req.URL.String() {
				case project + "/releases/download/v2.0.0/" + sums:
					if tc.test == "manifest" {
						return response(200, strings.ToUpper(line)), nil
					}
					return response(200, line), nil
				case a.URL:
					switch tc.test {
					case "redirect", "foreign", "downgrade", "userinfo", "port", "signature":
						resp := response(302, "")
						resp.Header.Set("Location", target)
						return resp, nil
					case "short":
						return response(200, payload[1:]), nil
					case "long":
						resp := response(200, payload+"!")
						resp.ContentLength = -1
						return resp, nil
					case "body":
						return response(200, strings.ToUpper(payload)), nil
					}
				case target:
					if tc.test == "signature" {
						return nil, errors.New("private=secret")
					}
					if tc.test != "redirect" {
						t.Fatal("unsafe redirect")
					}
				default:
					t.Fatal("unexpected URL")
				}
				return response(200, payload), nil
			})
			name, err := c.Download(t.Context(), r, Portable, nil)
			if err != tc.want {
				t.Fatalf("expected %v, got %v", tc.want, err)
			}
			expected := filepath.Join(dir, "updates", "2.0.0", a.Name)
			if tc.want == nil {
				b, err := os.ReadFile(name)
				if err != nil || name != expected || string(b) != payload {
					t.Fatal("invalid delivery", err)
				}
			} else {
				if name != "" {
					t.Fatal("failed download delivered")
				}
				if _, err := os.Stat(expected); !os.IsNotExist(err) {
					t.Fatal("unexpected package")
				}
			}
			if _, err := os.Stat(expected + ".part"); !os.IsNotExist(err) {
				t.Fatal("partial")
			}
		})
	}
}

func TestDownloadRateLimit(t *testing.T) {
	for _, target := range []string{"package", "checksum"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			r := testRelease()
			line := hashText([]byte(payload)) + "  " + r.Name(Portable) + "\n"
			r.assets = append(r.assets, testAsset(sums, line))
			now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			calls := 0
			start := func() *Client {
				c := New(dir, dir, "1.0.0", true)
				c.now = func() time.Time { return now }
				c.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
					calls++
					if strings.HasSuffix(req.URL.Path, "/"+sums) && target == "package" {
						return response(200, line), nil
					}
					limited := response(http.StatusTooManyRequests, "")
					limited.Header.Set("Retry-After", "120")
					return limited, nil
				})
				return c
			}
			check := func(c *Client) {
				t.Helper()
				if path, err := c.Download(t.Context(), r, Portable, nil); err != ErrLimited || path != "" {
					t.Fatal(path, err)
				}
			}
			c := start()
			check(c)
			first := calls
			if first == 0 {
				t.Fatal("missing initial request")
			}
			check(c)
			now = now.Add(119 * time.Second)
			c = start()
			check(c)
			if calls != first {
				t.Fatalf("got %d requests during retry interval, want 0", calls-first)
			}
			now = now.Add(time.Second)
			check(c)
			if calls != 2*first {
				t.Fatal("request did not resume on expiry")
			}
		})
	}
}

// Exercise the actual publication primitive after verification. Both partials
// must contend for one final name without a check-then-rename window.
func TestPublishVerifiedFileOnce(t *testing.T) {
	dir := t.TempDir()
	parent, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	const name = "package.zip"
	type result struct {
		id  os.FileInfo
		err error
	}
	ready := make(chan struct{})
	results := make(chan result, 2)
	var files []*os.File
	for _, base := range []string{"one", "two"} {
		f, err := stagePackage(parent, base)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
		if _, err := io.WriteString(f, payload); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if err := verify(t.Context(), f, io.Discard, int64(len(payload)), hashText([]byte(payload)), nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		go func() {
			id, err := f.Stat()
			<-ready
			if err == nil {
				err = publishPackage(f, parent, name)
			}
			if err != nil {
				_ = discardPackage(f)
			}
			_ = f.Close()
			results <- result{id, err}
		}()
	}
	close(ready)
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || b.err == nil {
		t.Fatalf("expected one publication, got %v and %v", a.err, b.err)
	}
	st, err := os.Stat(filepath.Join(dir, name))
	if err != nil || !os.SameFile(st, a.id) {
		t.Fatal("winner changed", err)
	}
}

func TestDownloadCacheCompetition(t *testing.T) {
	for _, mode := range []string{"collision", "swap", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			dataDir, cacheDir := t.TempDir(), t.TempDir()
			c := New(dataDir, cacheDir, "1.0.0", true)
			c.transport = roundTrip(func(*http.Request) (*http.Response, error) { return response(200, payload), nil })
			r := testRelease()
			target := filepath.Join(c.cache, r.Version(), r.Name(Portable))
			part := target + ".part"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			atBarrier, proceed := make(chan struct{}), make(chan struct{})
			done := make(chan struct{})
			var path string
			var err error
			go func() {
				defer close(done)
				path, err = c.Download(ctx, r, Portable, func(n, total int64) {
					if n == total {
						close(atBarrier)
						<-proceed
					}
				})
			}()
			select {
			case <-atBarrier:
			case <-done:
				t.Fatal("download ended before publication", err)
			case <-time.After(5 * time.Second):
				t.Fatal("download stalled")
			}
			competitor := target
			if mode != "collision" {
				competitor = part
			}
			// The last progress callback holds the verified file open. A
			// Windows writer with exclusive ownership prevents substitution.
			// Linux can instead keep its temporary inode entirely unnamed.
			var original os.FileInfo
			var locked bool
			if mode != "collision" {
				original, _ = os.Lstat(part)
				if original != nil {
					// Force Windows to load the identity before the path changes.
					if !os.SameFile(original, original) {
						t.Error("could not pin original file identity")
					}
					if moveErr := os.Rename(part, part+".moved"); moveErr != nil {
						if runtime.GOOS != "windows" {
							t.Error(moveErr)
						}
						locked = true
						if writeErr := os.WriteFile(part, []byte("changed"), 0600); writeErr == nil {
							t.Error("verified file remained writable")
						}
					}
				}
			}
			// Identical data still does not transfer ownership of the other file.
			data := "competitor"
			if mode == "swap" {
				data = payload
			}
			var other os.FileInfo
			if !locked {
				if writeErr := os.WriteFile(competitor, []byte(data), 0600); writeErr != nil {
					t.Error(writeErr)
				}
				other, _ = os.Lstat(competitor)
				if !os.SameFile(other, other) {
					t.Error("could not pin competitor identity")
				}
			}
			if mode == "cancel" {
				cancel()
			}
			close(proceed)
			<-done
			if !locked {
				b, readErr := os.ReadFile(competitor)
				info, _ := os.Lstat(competitor)
				if readErr != nil || string(b) != data || !os.SameFile(other, info) {
					t.Error("competing file moved, replaced or deleted")
				}
			}
			if mode == "collision" || mode == "cancel" {
				if err == nil || path != "" {
					t.Fatal("unexpected delivery", path, err)
				}
			} else if err == nil {
				published, _ := os.Lstat(path)
				if path != target || original != nil && !os.SameFile(original, published) || os.SameFile(other, published) {
					t.Fatal("published different file")
				}
				if data, readErr := os.ReadFile(path); readErr != nil || string(data) != payload {
					t.Fatal("published bytes differ from verified download")
				}
			} else if locked || original == nil {
				t.Fatal("could not publish protected file", err)
			}
			if err != nil && mode != "collision" {
				if _, statErr := os.Lstat(target); !os.IsNotExist(statErr) {
					t.Fatal("unexpected installable file")
				}
			}
			if !locked {
				checkOther := func() {
					t.Helper()
					b, err := os.ReadFile(competitor)
					st, _ := os.Lstat(competitor)
					if err != nil || string(b) != data || !os.SameFile(other, st) {
						t.Fatal("lost competitor after retry or cleanup", err)
					}
				}
				retry, err := c.Download(t.Context(), r, Portable, nil)
				checkOther()
				if err != nil || retry == competitor || filepath.Base(retry) != r.Name(Portable) || c.Reverify(t.Context(), retry) != nil {
					t.Fatal("retry did not produce a verified package beside the competitor", err)
				}
				next := New(dataDir, cacheDir, "1.0.0", true)
				next.Cleanup()
				checkOther()
				next.transport = roundTrip(func(*http.Request) (*http.Response, error) {
					t.Fatal("lost verified cache entry on restart")
					return nil, ErrNetwork
				})
				if reused, err := next.Download(t.Context(), r, Portable, nil); err != nil || reused != retry {
					t.Fatal("cache not reused", err)
				}
				New(dataDir, cacheDir, r.Version(), true).Cleanup()
				checkOther()
				if _, err := os.Lstat(retry); !os.IsNotExist(err) {
					t.Fatal("owned retry survived upgrade")
				}
			}
		})
	}
}

func TestCacheReplacedAfterDownload(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		retry      bool
	}{
		{"different-length", "user file", true},
		{"wrong-digest", strings.ToUpper(payload), true},
		{"same-content", payload, true},
		{"upgrade-without-retry", payload, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir, cacheDir := t.TempDir(), t.TempDir()
			r := testRelease()
			start := func(version string) *Client {
				c := New(dataDir, cacheDir, version, true)
				c.transport = roundTrip(func(*http.Request) (*http.Response, error) { return response(200, payload), nil })
				return c
			}
			get := func(c *Client, k Kind) string {
				t.Helper()
				path, err := c.Download(t.Context(), r, k, nil)
				if err != nil || c.Reverify(t.Context(), path) != nil {
					t.Fatal("download or verification failed", err)
				}
				return path
			}
			c := start("1.0.0")
			sibling := get(c, Portable)
			path := get(c, Installed)
			old, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			other := path + ".other"
			if err := os.WriteFile(other, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(other, old.ModTime(), old.ModTime()); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(other, path); err != nil {
				t.Fatal(err)
			}
			if err := c.Reverify(t.Context(), path); err == nil {
				t.Fatal("verified a substituted file for reveal")
			}
			replacement, err := os.Stat(path)
			if err != nil || !os.SameFile(replacement, replacement) {
				t.Fatal("cannot pin fixture identity", err)
			}
			check := func() {
				t.Helper()
				b, err := os.ReadFile(path)
				st, _ := os.Lstat(path)
				if err != nil || string(b) != tc.body || !os.SameFile(replacement, st) {
					t.Fatal("replaced package was not preserved", err)
				}
			}
			next := start("1.0.0")
			next.Cleanup()
			check()
			owned := []string{sibling}
			if tc.retry {
				retry := get(next, Installed)
				check()
				if retry == path {
					t.Fatal("adopted a replacement as an owned download")
				}
				owned = append(owned, retry)
			}
			start("2.0.0").Cleanup()
			check()
			for _, p := range owned {
				if _, err := os.Stat(p); !os.IsNotExist(err) {
					t.Fatal("owned package survived upgrade", p)
				}
			}
		})
	}
}

func TestCacheOccupiedPartial(t *testing.T) {
	data, cache := t.TempDir(), t.TempDir()
	c := New(data, cache, "1.0.0", true)
	c.transport = roundTrip(func(*http.Request) (*http.Response, error) { return response(200, payload), nil })
	r := testRelease()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := c.Download(ctx, r, Installed, func(n, total int64) { cancel() }); err != context.Canceled {
		t.Fatal(err)
	}
	dir := filepath.Join(c.cache, r.Version())
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(dir, r.Name(Installed)+".part")
	if err := os.WriteFile(partial, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	next := New(data, cache, "1.0.0", true)
	next.transport = c.transport
	next.Cleanup()
	path, err := next.Download(t.Context(), r, Installed, nil)
	if err != nil || next.Reverify(t.Context(), path) != nil {
		t.Fatal("occupied partial blocked retry", err)
	}
	New(data, cache, r.Version(), true).Cleanup()
	if b, err := os.ReadFile(partial); err != nil || string(b) != "unrelated" {
		t.Fatal("unowned partial changed", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("owned package survived cleanup")
	}
}

func TestCacheDirectorySubstituted(t *testing.T) {
	data, cache := t.TempDir(), t.TempDir()
	c := New(data, cache, "1.0.0", true)
	c.transport = roundTrip(func(*http.Request) (*http.Response, error) { return response(200, payload), nil })
	r := testRelease()
	path, err := c.Download(t.Context(), r, Installed, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	if err := os.Rename(dir, dir+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir+".old", filepath.Base(path)), path); err != nil {
		t.Fatal(err)
	}
	if err := c.Reverify(t.Context(), path); err == nil {
		t.Fatal("accepted a replacement parent")
	}
	New(data, cache, r.Version(), true).Cleanup()
	if b, err := os.ReadFile(path); err != nil || string(b) != payload {
		t.Fatal("deleted through a replacement parent", err)
	}
}

func TestCacheInterruptedStage(t *testing.T) {
	for _, mode := range []string{"unfinished", "substituted", "published"} {
		t.Run(mode, func(t *testing.T) {
			data, cache := t.TempDir(), t.TempDir()
			c := New(data, cache, "1.0.0", true)
			r := testRelease()
			name := r.Name(Portable)
			e, dir, err := c.reserve(r.Version())
			if err != nil {
				t.Fatal(err)
			}
			f, err := stagePackage(dir, name)
			if err != nil {
				t.Fatal(err)
			}
			e.Pending = true
			e.FileID = cacheIdentity(f)
			if err := c.saveIndex(cacheIndex{name: e}); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(f, payload); err != nil {
				t.Fatal(err)
			}
			if mode == "published" {
				if err := publishPackage(f, dir, name); err != nil {
					t.Fatal(err)
				}
			}
			// Simulate process exit before the deferred discard or final receipt.
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			dir.Close()
			target := filepath.Join(c.cache, e.Folder, name)
			partial := target + ".part"
			if mode == "substituted" {
				if runtime.GOOS == "windows" {
					if err := os.Rename(partial, partial+".old"); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(partial, []byte(payload), 0600); err != nil {
					t.Fatal(err)
				}
			}
			next := New(data, cache, "1.0.0", true)
			next.Cleanup()
			switch mode {
			case "unfinished":
				if _, err := os.Lstat(partial); !os.IsNotExist(err) {
					t.Fatal("owned partial survived restart")
				}
			case "substituted":
				if b, err := os.ReadFile(partial); err != nil || string(b) != payload {
					t.Fatal("replacement partial lost", err)
				}
			case "published":
				next.transport = roundTrip(func(*http.Request) (*http.Response, error) {
					t.Fatal("redownload after publication")
					return nil, ErrNetwork
				})
				if path, err := next.Download(t.Context(), r, Portable, nil); err != nil || path != target {
					t.Fatal("published file lost", err)
				}
				New(data, cache, r.Version(), true).Cleanup()
				if _, err := os.Lstat(target); !os.IsNotExist(err) {
					t.Fatal("owned package survived upgrade")
				}
			}
		})
	}
}

func TestCancelRetryCacheCleanup(t *testing.T) {
	root := t.TempDir()
	c := New(root, root, "1.0.0", true)
	r := testRelease()
	calls := 0
	c.transport = roundTrip(func(*http.Request) (*http.Response, error) { calls++; return response(200, payload), nil })
	ctx, cancel := context.WithCancel(t.Context())
	partial := filepath.Join(c.cache, r.Version(), r.Name(Installed)+".part")
	if _, err := c.Download(ctx, r, Installed, func(n, total int64) {
		if n != total || n != int64(len(payload)) {
			t.Fatal("progress")
		}
		if _, err := os.Stat(partial); (runtime.GOOS == "windows" && err != nil) || (runtime.GOOS == "linux" && !os.IsNotExist(err)) {
			t.Fatal("expected a Windows partial or an unnamed Linux file", err)
		}
		cancel()
	}); err != context.Canceled {
		t.Fatal(err)
	}
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Fatal("partial")
	}
	get := func() string {
		t.Helper()
		name, err := c.Download(t.Context(), r, Installed, nil)
		if err != nil {
			t.Fatal(err)
		}
		return name
	}
	name := get()
	if err := c.Reverify(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	if get() != name || calls != 2 {
		t.Fatal("cache not reused")
	}
	if err := os.WriteFile(name, []byte(strings.ToUpper(payload)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.Reverify(t.Context(), name); err != ErrChecksum {
		t.Fatal("tampering before reveal", err)
	}
	if path, err := c.Download(t.Context(), r, Installed, nil); err != ErrChecksum || path != "" {
		t.Fatal("tampered file delivered", err)
	}
	get()
	other := filepath.Join(c.cache, "1.0.0", r.Name(Installed))
	if err := os.MkdirAll(filepath.Dir(other), 0700); err != nil {
		t.Fatal(err)
	}
	unrelated := name + ".mine"
	for _, path := range []string{unrelated, other, partial} {
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c.Cleanup()
	if _, err := os.Stat(name); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(partial); err != nil || string(data) != "keep" {
		t.Fatal("deleted an unrelated file matching the partial name", err)
	}
	New(root, root, "2.0.0", true).Cleanup()
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("old update retained")
	}
	for _, path := range []string{other, unrelated, partial} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("removed unrelated file")
		}
	}
}
