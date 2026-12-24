package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern"
	"github.com/jacketzc/Hoptern/internal/update"
)

type updateTransport struct {
	started  chan struct{}
	complete chan struct{}
}

func (f *updateTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	const contents = "test package"
	name := newUpdateName()
	resp := &http.Response{StatusCode: 200, Header: make(http.Header), ContentLength: -1}
	if req.URL.Host == "api.github.com" {
		raw := fmt.Sprintf(`{"tag_name":"v9.9.9","body":"## 中文\n更新\n## English\nPlain text only","assets":[{"name":%q,"state":"uploaded","size":%d,"browser_download_url":"https://github.com/jacketzc/Hoptern/releases/download/v9.9.9/%s","digest":"sha256:%x"}]}`, name, len(contents), name, sha256.Sum256([]byte(contents)))
		resp.Body = io.NopCloser(strings.NewReader(raw))
		return resp, nil
	}
	rd, wr := io.Pipe()
	resp.Body = rd
	go func() {
		defer wr.Close()
		if _, err := io.WriteString(wr, contents[:1]); err != nil {
			return
		}
		close(f.started)
		select {
		case <-req.Context().Done():
		case <-f.complete:
			_, _ = io.WriteString(wr, contents[1:])
		}
	}()
	return resp, nil
}

func newUpdateName() string {
	if os.PathSeparator == '\\' {
		return "Hoptern-9.9.9-windows-x64.zip"
	}
	return "hoptern-9.9.9-linux-amd64.tar.gz"
}

func updateFixture(t *testing.T) (*app, *ui.Tester, *updateTransport, string) {
	t.Helper()
	a, w := fixtureWindow(t)
	f := &updateTransport{make(chan struct{}), make(chan struct{})}
	cache := t.TempDir()
	original := http.DefaultTransport
	http.DefaultTransport = f
	a.updates.client = update.New(a.dir, cache, hoptern.Version(), true)
	http.DefaultTransport = original
	a.updates.kind = ""
	return a, w, f, filepath.Join(cache, "updates", "9.9.9", newUpdateName())
}

func TestUpdateNoticeAndSettings(t *testing.T) {
	a, w, _, _ := updateFixture(t)
	r, err := a.updates.client.Check(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	a.notice.Set(failure("Keep this error"))
	a.offerUpdate(r)
	w.Frame()
	if !w.HasText("Keep this error") || w.HasText("→") || a.modal.Peek() {
		t.Fatal("covered error")
	}
	a.settings()
	a.notice.Set(message{})
	w.Frame()
	if w.HasText("→ v9.9.9") || !w.Checked("Automatically check GitHub for updates on this device") {
		t.Fatal("settings or reminder")
	}
	if err := w.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.Click("v" + hoptern.Version() + " → v9.9.9"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.Click("Skip this version"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if w.HasText("→ v9.9.9") {
		t.Fatal("skip ignored")
	}
	a.settings()
	w.Frame()
	if err := w.Click("Automatically check GitHub for updates on this device"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.Click("Apply"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if update.New(a.dir, t.TempDir(), hoptern.Version(), true).Automatic() {
		t.Fatal("setting lost")
	}
}

func TestUpdateDownloadLifecycle(t *testing.T) {
	for _, complete := range []bool{false, true} {
		t.Run(fmt.Sprint(complete), func(t *testing.T) {
			a, w, f, name := updateFixture(t)
			click := func(label string) {
				t.Helper()
				if err := w.Click(label); err != nil {
					t.Fatal(err)
				}
				w.Frame()
			}
			click("Help")
			click("Check for updates…")
			mappingWait(t, w, func() bool { return !a.updates.checking })
			if !w.HasText("Plain text only") || w.HasText("Download 0.0 MiB") {
				t.Fatal("unknown package or release notes")
			}
			click("Installer")
			if !w.HasText("Package missing") {
				t.Fatal("missing package")
			}
			click("Portable")
			if !w.HasText(newUpdateName()) {
				t.Fatal("package switch")
			}
			click("Download 0.0 MiB")
			select {
			case <-f.started:
			case <-time.After(5 * time.Second):
				t.Fatal("download not started", a.updates.err)
			}
			w.Frame()
			click("Close")
			a.requestQuit()
			w.Frame()
			if !w.HasText("Quitting cancels the update download") {
				t.Fatal("missing confirmation")
			}
			click("Cancel")
			if _, err := os.Stat(name + ".part"); err != nil || a.closing || a.updates.cancelDownload == nil {
				t.Fatal("cancel quit stopped download", err)
			}
			if complete {
				close(f.complete)
				mappingWait(t, w, func() bool { return a.updates.cancelDownload == nil })
				if a.updates.path != name {
					t.Fatal("no verified file", a.updates.err)
				}
				click("v" + hoptern.Version() + " → v9.9.9")
				if !w.HasText("extract into a new folder") || !w.HasText("Open download folder") {
					t.Fatal("handoff")
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				a.tabs = append(a.tabs, &tab{failed: ui.NewSignal(false), cancel: cancel})
				click("Quit Hoptern")
				mappingWait(t, w, func() bool { return w.HasText("Active terminals 1") })
				click("Cancel")
				if ctx.Err() != nil {
					t.Fatal("session closed on cancel")
				}
			}
			a.requestQuit()
			w.Frame()
			click("Quit")
			select {
			case <-a.shutdownDone:
			case <-time.After(9 * time.Second):
				t.Fatal("shutdown timeout")
			}
			if a.shutdownErr != nil {
				t.Fatal(a.shutdownErr)
			}
			if _, err := os.Stat(name + ".part"); !os.IsNotExist(err) {
				t.Fatal("partial survived quit")
			}
			if _, err := os.Stat(name); (err == nil) != complete {
				t.Fatal("incorrect download retention", err)
			}
		})
	}
}
