package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"golang.org/x/crypto/ssh"
)

// Give the disposable SFTP fixture an encrypted identity so the normal
// terminal login can remember its passphrase through the real writer.
func protectFixtureKey(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParseRawPrivateKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	pass := rand.Text()
	block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte(pass))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	return pass
}

func TestRememberLiveFileRoutes(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	for _, jump := range []bool{false, true} {
		name := "direct"
		if jump {
			name = "shared jump"
		}
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			a, w := jumpEditor(t)
			a.ssh = remote.New(a.dir)
			a.fileRev = ui.NewSignal(0)
			peer := loopbackFiles(t, a.dir)
			p := peer.Profile
			login := p
			if jump {
				dir := t.TempDir()
				gateway := loopbackFiles(t, dir)
				gateway.forwarding.Store(&mappingPeer{target: p.Port})
				login = gateway.Profile
				login.ID = "gateway"
				p.JumpID = login.ID
				key, err := os.ReadFile(filepath.Join(dir, "known_hosts"))
				if err != nil {
					t.Fatal(err)
				}
				f, err := os.OpenFile(filepath.Join(a.dir, "known_hosts"), os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					t.Fatal(err)
				}
				_, err = f.Write(key)
				if closeErr := f.Close(); err != nil || closeErr != nil {
					t.Fatal("could not add fixture host key")
				}
			}
			pass := protectFixtureKey(t, login.KeyPath)
			a.data = a.data.With(login, false).With(p, false)
			if err := a.initFiles(); err != nil {
				t.Fatal(err)
			}
			a.jobs.Go(func() { a.writeLoop(&testVault{}) })
			t.Cleanup(func() { a.shutdown(); a.jobs.Wait() })
			a.openFiles(p)
			page := a.current.Peek()
			mappingWait(t, w, func() bool { return w.HasText("Key passphrase") })
			if w.HasExactText("Remember") {
				t.Fatal("SFTP offered to remember credentials")
			}
			w.Type(pass)
			jumpClick(t, w, "Continue")
			mappingWait(t, w, func() bool { return page.files.online && page.files.remote.ready() })
			client := page.files.lease.Client
			key := editKey(page.actual, page.files.lease, path.Join(peer.root, "edit.txt"))
			digest := editHash("fixture")
			edit := &editCopy{
				record: editRecord{editIdentity: key, Original: digest, Uploaded: digest},
				latest: digest, autoName: "automatic.txt",
			}
			edit.activate(page.actual)
			a.edits.copies[key] = edit
			editCtx := edit.ctx

			a.queue.SetLimit(128 * 1024)
			src := filepath.Join(home, "payload")
			payload := bytes.Repeat([]byte("fixture"), 128*1024)
			if err := os.WriteFile(src, payload, 0600); err != nil {
				t.Fatal(err)
			}
			a.enqueueFiles(page, true, []string{src}, peer.root)
			mappingWait(t, w, func() bool {
				tasks := a.queue.Snapshot()
				return len(tasks) == 1 && tasks[0].Offset > 0 && tasks[0].Offset < tasks[0].Size
			})
			a.open(login, nil)
			term := a.current.Peek()
			mappingWait(t, w, func() bool { return w.HasExactText("Remember") })
			w.Type(pass)
			jumpClick(t, w, "Remember")
			jumpClick(t, w, "Continue")
			mappingWait(t, w, func() bool {
				saved, _ := a.data.Find(login.ID)
				return term.term != nil && !a.writing && saved.CredentialRef != ""
			})
			if !a.currentRoute(term.actual) || !a.currentRoute(page.actual) || !page.files.online ||
				page.files.lease.Client != client || editCtx.Err() != nil || !a.matchesEdit(page, edit) {
				t.Fatal("credential publication invalidated a live terminal, browser or edit")
			}
			if !jump {
				a.filesFromTerminal(term)
			} else {
				a.openFiles(p)
			}
			if a.current.Peek() != page || len(a.tabs) != 2 {
				t.Fatal("existing browser was not reused")
			}
			current, _ := a.data.Find(p.ID)
			next := a.destination(current)
			if next == page.actual || !a.sameLiveRoute(page.actual, next) || !a.ssh.Connected(term.actual) {
				t.Fatal("lost the original transport or failed to publish the new reference")
			}
			// A later terminal opener uses the new credentials. Its queue
			// reconnect must leave the original, still running job alone.
			a.reconnectTransfers(next)
			task := a.queue.Snapshot()[0]
			if task.State != transfer.Running || task.Target != page.actual || a.authorizeTask(task) != nil {
				t.Fatal("reconnect interrupted or rebound the original upload")
			}
			a.queue.SetLimit(0)
			mappingWait(t, w, func() bool { return a.queue.Snapshot()[0].State == transfer.Completed })
			got, err := os.ReadFile(path.Join(peer.root, "payload"))
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatal("running upload did not finish intact")
			}
			if _, target := a.editForPath(page, path.Join(peer.root, "new.txt")); target != next {
				t.Fatal("new edit would use an obsolete credential")
			}
			a.closeTab(page)
			// Warm the new transport with the synthetic secret, without a system vault.
			session, err := a.filePool.Open(t.Context(), next, remote.Prompts{
				Secret: func(context.Context, remote.Endpoint, bool) (string, error) { return pass, nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Release()
			a.openFiles(current)
			reopened := a.current.Peek()
			mappingWait(t, w, func() bool { return reopened.files.online && reopened.files.remote.ready() })
			if reopened == page || reopened.actual != next || !a.matchesEdit(reopened, edit) ||
				edit.ctx != editCtx || editCtx.Err() != nil || edit.autoName != "automatic.txt" {
				t.Fatal("reopened browser lost the monitored copy")
			}
			lease := reopened.files.lease
			reopened.files.lease.HostKey = "different"
			if found, _ := a.editForPath(reopened, key.Remote); found == key || a.matchesEdit(reopened, edit) {
				t.Fatal("remembered route bypassed the host key")
			}
			reopened.files.lease = lease
			reopened.files.lease.JumpKey = "different"
			if found, _ := a.editForPath(reopened, key.Remote); found == key || a.matchesEdit(reopened, edit) {
				t.Fatal("remembered route bypassed the jump key")
			}
			reopened.files.lease = lease
			menu := ui.NewTester(func() {
				ui.MenuButton("Copies", func(m *ui.Menu) { a.editMenu(m, reopened) })
			}, 360, 120)
			defer menu.Close()
			menu.SetSystemMenus(true)
			menu.Frame()
			jumpClick(t, menu, "Copies")
			if err := menu.ChooseMenuItem(fileText(key.Remote), "Stop monitoring and automatic uploads"); err != nil {
				t.Fatal(err)
			}
			menu.Frame()
			if editCtx.Err() == nil || edit.ctx != nil || edit.autoName != "" {
				t.Fatal("reopened browser failed to revoke monitoring and automatic upload")
			}
			found, target := a.editForPath(reopened, key.Remote)
			if found != key || target != page.actual || a.edits.copies[found] != edit {
				t.Fatal("editing again would create a duplicate or rebind the original copy")
			}
			edit.activate(target)
			editCtx = edit.ctx
			changed, _ := a.data.Find(login.ID)
			changed.User = "different"
			a.data = a.data.With(changed, false).Reconcile()
			a.refreshFileRoutes()
			if a.currentRoute(term.actual) || reopened.files.online || editCtx.Err() == nil {
				t.Fatal("a real identity change did not invalidate the route")
			}
		})
	}
}

func TestRememberDownloadToRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, w := jumpEditor(t)
	peer := loopbackFiles(t, a.dir)
	p := peer.Profile
	a.data = a.data.With(p, false)
	start := func(a *app) {
		t.Helper()
		a.ssh = remote.New(a.dir)
		a.fileRev = ui.NewSignal(0)
		if err := a.initFiles(); err != nil {
			t.Fatal(err)
		}
		a.queue.SetLimit(128 * 1024)
		t.Cleanup(func() { a.shutdown(); a.jobs.Wait() })
	}
	start(a)
	source, dest := path.Join(peer.root, "source.txt"), filepath.Join(home, "renamed.txt")
	if err := os.WriteFile(source, bytes.Repeat([]byte("fixture"), 128*1024), 0600); err != nil {
		t.Fatal(err)
	}
	a.openFiles(p)
	page := a.current.Peek()
	mappingWait(t, w, func() bool { return page.files.online && page.files.remote.ready() })
	host := page.files.lease.HostKey
	p.Binding, p.CredentialRef = a.data.Binding(p), rand.Text()
	a.publishLogin(a.data.With(p, false))
	a.refreshFileRoutes()
	next := a.destination(p)
	if page.actual == next || !a.currentRoute(page.actual) || !page.files.online {
		t.Fatal("expected retained browser with a previous credential")
	}
	if err := a.data.Save(a.dir); err != nil {
		t.Fatal(err)
	}
	a.enqueueDownloadTo(page, source, dest)
	mappingWait(t, w, func() bool {
		jobs := a.queue.Snapshot()
		return len(jobs) == 1 && jobs[0].Offset > 0 && jobs[0].Offset < jobs[0].Size
	})
	job := a.queue.Snapshot()[0]
	if err := a.queue.Action(job.ID, "pause", "", false); err != nil {
		t.Fatal(err)
	}
	a.shutdown()
	a.jobs.Wait()
	if a.fileErr != nil {
		t.Fatal(a.fileErr)
	}

	// A new application has only the persisted profiles and transfer manifest.
	restarted, view := jumpEditor(t)
	data, lock, err := profile.Load(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	restarted.dir, restarted.data = a.dir, data
	start(restarted)
	jobs := restarted.queue.Snapshot()
	if len(jobs) != 1 || jobs[0].ID != job.ID || jobs[0].State != transfer.Paused ||
		jobs[0].Target != next || jobs[0].Source != source || jobs[0].Destination != dest ||
		jobs[0].HostKey != host || jobs[0].Offset < job.Offset {
		t.Fatal("Download to did not restore the paused job on the saved route")
	}
	if restarted.queue.Authorize(job.ID, page.actual) {
		t.Fatal("restored download accepted the obsolete credential")
	}
	if err := restarted.resumeTask(job.ID, "resume", false); err != nil {
		t.Fatal(err)
	}
	mappingWait(t, view, func() bool {
		resumed := restarted.queue.Snapshot()[0]
		return resumed.State == transfer.Running && resumed.Offset > jobs[0].Offset
	})
}

func TestRememberRouteIsolation(t *testing.T) {
	jump := profile.Profile{ID: "j", Host: loopIP, Port: 22, User: "tester"}
	p := profile.Profile{ID: "p", Host: loopIP, Port: 23, User: "tester", JumpID: jump.ID}
	a := &app{data: profile.Data{Profiles: []profile.Profile{jump, p}}}
	first := a.destination(p)
	stale := newLoginSecrets(a.data, p)
	p.Binding, p.CredentialRef = a.data.Binding(p), rand.Text()
	a.publishLogin(a.data.With(p, false))
	second := a.destination(p)
	jump.Binding, jump.CredentialRef = a.data.Binding(jump), rand.Text()
	a.publishLogin(a.data.With(jump, false))
	last := a.destination(p)
	if !a.currentRoute(first) || !a.currentRoute(second) || !a.currentRoute(last) || stale.current(a.data) {
		t.Fatal("successive remembers lost a route or made a stale login eligible")
	}
	unrelated := last
	unrelated.CredentialRef = rand.Text()
	mixed := first
	mixed.Jump = last.Jump
	if a.currentRoute(unrelated) || a.currentRoute(mixed) || a.sameLiveRoute(unrelated, first) {
		t.Fatal("accepted a credential pair that was never published together")
	}
	// An explicit profile edit retains the original invalidation rules.
	p.CredentialRef = rand.Text()
	a.data = a.data.With(p, false)
	a.refreshFileRoutes()
	if a.currentRoute(first) || a.currentRoute(last) || a.sameLiveRoute(first, last) {
		t.Fatal("credential edit retained a prior login alias")
	}
}
