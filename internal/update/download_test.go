package update

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		if _, err := os.Stat(partial); err != nil {
			t.Fatal(err)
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
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Fatal("stale partial")
	}
	New(root, root, "2.0.0", true).Cleanup()
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("old update retained")
	}
	for _, path := range []string{other, unrelated} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("removed unrelated file")
		}
	}
}
