package transfer

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/sftptest"
	"github.com/pkg/sftp"
)

func fixture(ctx context.Context, t remote.Target) (Lease, error) {
	a, b := net.Pipe()
	srv, err := sftptest.New(a, "/")
	if err != nil {
		return Lease{}, err
	}
	done := make(chan struct{})
	go func() { defer close(done); defer srv.Close(); _ = srv.Serve() }()
	client, err := sftp.NewClientPipe(b, b)
	if err != nil {
		b.Close()
		return Lease{}, err
	}
	return Lease{Client: client, HostKey: "test", Done: done, Release: func() { client.Close(); <-done }}, nil
}

func queue(t *testing.T, dir string, acquire Acquire) *Manager {
	t.Helper()
	m, err := New(dir, acquire)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { shutdown(t, m) })
	return m
}
func shutdown(t *testing.T, m *Manager) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := m.Close(ctx); err != nil {
		t.Error(err)
	}
}

func await(t *testing.T, m *Manager, idx int, match func(Task) bool) Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tasks := m.Snapshot()
		if idx < len(tasks) && match(tasks[idx]) {
			return tasks[idx]
		}
		time.Sleep(5 * time.Millisecond)
	}
	for i, j := range m.Snapshot() {
		t.Log(i, j.State, j.Reason, j.Offset)
	}
	t.Fatal("timed out waiting for task")
	return Task{}
}

func state(s string) func(Task) bool { return func(j Task) bool { return j.State == s } }

func request(t *testing.T, upload bool, data []byte) Request {
	t.Helper()
	d := t.TempDir()
	r := Request{Target: remote.Target{ID: "test"}, HostKey: "test", Upload: upload, Source: filepath.Join(d, "source"), Destination: filepath.Join(d, "destination")}
	if err := os.WriteFile(r.Source, data, 0600); err != nil {
		t.Fatal(err)
	}
	if upload {
		r.Destination = sftptest.Path(r.Destination)
	} else {
		r.Source = sftptest.Path(r.Source)
	}
	return r
}

func checkFile(t *testing.T, name string, data []byte) {
	t.Helper()
	got, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("unexpected file content, length %d, error %v", len(got), err)
	}
}

func TestRegular(t *testing.T) {
	for _, up := range []bool{true, false} {
		m := queue(t, t.TempDir(), fixture)
		data := bytes.Repeat([]byte("payload"), 25000)
		r := request(t, up, data)
		if err := m.Enqueue([]Request{r}); err != nil {
			t.Fatal(err)
		}
		await(t, m, 0, state(Completed))
		checkFile(t, r.Destination, data)
		if err := os.WriteFile(r.Destination, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := m.Enqueue([]Request{r}); err != nil {
			t.Fatal(err)
		}
		j := await(t, m, 1, state(Conflict))
		checkFile(t, r.Destination, []byte("original"))
		if err := m.Action(j.ID, "rename", "other", false); err != nil {
			t.Fatal(err)
		}
		await(t, m, 1, state(Completed))
		checkFile(t, filepath.Join(filepath.Dir(r.Destination), "other"), data)
		checkFile(t, r.Destination, []byte("original"))
	}
}

func TestApprovedSnapshot(t *testing.T) {
	m := queue(t, t.TempDir(), fixture)
	r := request(t, true, []byte("unapproved"))
	r.ExpectedDigest = fingerprint("another payload")
	id, err := m.EnqueueTracked(r)
	must(t, err)
	task := await(t, m, 0, state(Failed))
	if task.ID != id || task.InCommit || m.Relocate(id, r.Source) == nil {
		t.Fatal("lost approval binding")
	}
	if _, err := os.Stat(r.Destination); !os.IsNotExist(err) {
		t.Fatal("published unapproved bytes")
	}
}
