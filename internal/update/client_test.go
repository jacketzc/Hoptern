package update

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func response(code int, s string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(s)), ContentLength: int64(len(s))}
}

func releaseJSON(tag string) string { return fmt.Sprintf("{\"tag_name\":%q}", tag) }

func TestVersionAndNotes(t *testing.T) {
	for _, tc := range []struct {
		current, tag   string
		newer, invalid bool
	}{
		{"0.1.9", "v0.1.10", true, false}, {"v0.1.10", "0.1.9", false, false},
		{"0.1.10", "0.1.10", false, false}, {"0.1.10-rc.10", "0.1.10", true, false},
		{"0.1.11-rc.1", "v0.1.10", false, false}, {"0.1.1", "0.1.2-rc.1", false, true},
		{"dev", "0.1.2", false, true}, {"0.1.1", "0.1.02", false, true},
		{"0.1.1", "vv0.1.2", false, true}, {"0.1.1", "65536.0.1", false, true},
		{"0.1.1", "v1.0.0/../x", false, true}, {"0.1.1", "v1.0", false, true},
	} {
		r, err := decodeRelease([]byte(releaseJSON(tc.tag)), tc.current)
		if (r != nil) != tc.newer || (err != nil) != tc.invalid {
			t.Errorf("%+v: %v %v", tc, r, err)
		}
	}
	for _, flag := range []string{"draft", "prerelease"} {
		raw := fmt.Sprintf("{\"tag_name\":\"v2.0.0\",%q:true}", flag)
		if _, err := decodeRelease([]byte(raw), "1.0.0"); err != ErrRelease {
			t.Fatal(flag)
		}
	}
	r := Release{body: "## English\r\ntext [link](file:///x)\n## 中文\n更新"}
	if r.Notes("en") != "text [link](file:///x)" || r.Notes("zh") != "更新" {
		t.Fatal("notes")
	}
	r.body = "## English\nOnly one heading\n## Next"
	if r.Notes("zh") != r.body || r.Notes("en") != r.body {
		t.Fatal("incomplete notes")
	}
}

func TestKinds(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "hoptern")
	if Detect(exe) != "" {
		t.Fatal("no marker")
	}
	for _, tc := range []struct {
		marker         string
		kind           Kind
		linux, windows string
	}{
		{"installed", Installed, "hoptern_0.1.2_amd64.deb", "Hoptern-0.1.2-x64-Setup.exe"},
		{"portable", Portable, "hoptern-0.1.2-linux-amd64.tar.gz", "Hoptern-0.1.2-windows-x64.zip"},
		{"development", "", "", ""}, {"../temp", "", "", ""},
	} {
		if err := os.WriteFile(filepath.Join(root, "hoptern.package"), []byte(tc.marker+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		k := Detect(exe)
		if k != tc.kind || packageName("windows", "0.1.2", k) != tc.windows || packageName("linux", "0.1.2", k) != tc.linux {
			t.Fatal(tc)
		}
	}
}

func TestDailyChecksAndReminders(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	var requests int
	tag := "v0.1.10"
	start := func(packaged bool) *Client {
		c := New(dir, dir, "0.1.9", packaged)
		c.now = func() time.Time { return now }
		c.transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != latest || r.Method != "GET" || r.Body != nil || r.UserAgent() != "Hoptern" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatal("not anonymous latest")
			}
			requests++
			return response(200, releaseJSON(tag)), nil
		})
		return c
	}
	c := start(false)
	check := func(manual bool, want error) *Release {
		t.Helper()
		r, err := c.Check(t.Context(), manual)
		if err != want || (r == nil) != (want != nil) {
			t.Fatal(requests, err, want)
		}
		return r
	}
	check(false, ErrDeferred)
	check(true, nil)
	if requests != 1 {
		t.Fatal(requests)
	}
	c = start(true)
	r := check(false, nil)
	if !c.ShouldNotify(r) {
		t.Fatal("default")
	}
	c = start(true)
	check(false, ErrDeferred)
	now = now.Add(time.Hour)
	if err := c.RemindLater(); err != nil {
		t.Fatal(err)
	}
	c = start(true)
	now = now.Add(23 * time.Hour)
	check(false, ErrDeferred)
	if c.ShouldNotify(check(true, nil)) {
		t.Fatal("too early")
	}
	now = now.Add(time.Hour)
	if !c.ShouldNotify(check(false, nil)) {
		t.Fatal("missed reminder")
	}
	if err := c.Skip(r); err != nil {
		t.Fatal(err)
	}
	c = start(true)
	if c.ShouldNotify(check(true, nil)) {
		t.Fatal("forgot skip")
	}
	tag = "0.1.11"
	now = now.Add(24 * time.Hour)
	if !c.ShouldNotify(check(false, nil)) {
		t.Fatal("skipped newer release")
	}
	if c.SetAutomatic(false) != nil {
		t.Fatal("save")
	}
	c = start(true)
	now = now.Add(48 * time.Hour)
	check(false, ErrDeferred)
	check(true, nil)
	if requests != 7 {
		t.Fatal(requests)
	}
}

func TestRateLimitTimeout(t *testing.T) {
	root := t.TempDir()
	c := New(root, root, "0.1.2", true)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.transport = roundTrip(func(*http.Request) (*http.Response, error) {
		r := response(403, "")
		r.Header.Set("Retry-After", "7200")
		return r, nil
	})
	if _, err := c.Check(t.Context(), true); err != ErrLimited {
		t.Fatal(err)
	}
	c = New(root, root, "0.1.2", true)
	c.now = func() time.Time { return now }
	c.timeout = 10 * time.Millisecond
	c.transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	now = now.Add(time.Hour)
	if _, err := c.Check(t.Context(), true); err != ErrLimited {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if _, err := c.Check(t.Context(), true); err != ErrTimeout {
		t.Fatal(err)
	}
}

func TestConcurrentAndDisable(t *testing.T) {
	for _, join := range []bool{true, false} {
		c := New(t.TempDir(), t.TempDir(), "1.0.0", true)
		var calls atomic.Int32
		started := make(chan struct{})
		resume := make(chan struct{})
		c.transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-resume:
				return response(200, releaseJSON("v2.0.0")), nil
			}
		})
		result := make(chan error, 2)
		check := func(manual bool) {
			_, err := c.Check(context.Background(), manual)
			result <- err
		}
		go check(false)
		<-started
		if join {
			go check(true)
			deadline := time.Now().Add(time.Second)
			for {
				c.mu.Lock()
				joined := c.active != nil && c.active.manual
				c.mu.Unlock()
				if joined {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("manual check did not join")
				}
				time.Sleep(time.Millisecond)
			}
		}
		if err := c.SetAutomatic(false); err != nil {
			t.Fatal(err)
		}
		if join {
			close(resume)
			if <-result != nil || <-result != nil {
				t.Fatal("manual check canceled")
			}
		} else if err := <-result; err != context.Canceled {
			t.Fatal(err)
		}
		if calls.Load() != 1 {
			t.Fatal(calls.Load())
		}
	}
}
