package localpty

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// A detached process keeps the slave open until the test explicitly releases
// it. It must outlive EOF, and must not be targeted by session cleanup.
func TestA5DetachedSlave(t *testing.T) {
	dir := isolatedHome(t)
	for _, name := range []string{"release", "ready"} {
		if err := syscall.Mkfifo(filepath.Join(dir, name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gate, err := os.OpenFile(filepath.Join(dir, "release"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	s := interactive(t, dir)
	defer gate.WriteString("go\n")
	send(t, s, "setsid -f /bin/sh -c 'echo ok >ready; read x <release; touch survived'; read x <ready; printf END; exit 17\n")
	result := make(chan error, 1)
	go func() {
		data, err := io.ReadAll(s)
		if err == nil && !bytes.Equal(data, []byte("END")) {
			err = errors.New("missing final output")
		}
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("detached slave blocked EOF")
	}
	waitCode(t, s, 17)
	if _, err := gate.WriteString("go\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "survived")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("detached process did not survive cleanup")
		}
		time.Sleep(time.Millisecond)
	}
}

// Freeze the parent at read until after enumeration. It forks and is
// reaped by the interactive shell before we inspect the old snapshot.
func TestA5RescanAfterFork(t *testing.T) {
	s := interactive(t, isolatedHome(t))
	sid := s.leader.Pid
	send(t, s, "/bin/sh -c 'echo READY; read x; sleep 60 & echo pid=$!'\n")
	until(t, s, "READY\r\n")
	scans := 0
	var child int
	err := finishJobs(func() (bool, error) {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			t.Fatal(err)
		}
		scans++
		if scans == 1 {
			send(t, s, "go\n")
			child = reportedPID(t, until(t, s, "test> "))
			if member, err := inSession(child, sid); err != nil || !member {
				t.Fatal("new child not in test session")
			}
		}
		live, err := signalSnapshot(entries, sid, syscall.SIGKILL)
		if scans == 1 && (live || err != nil) {
			t.Fatal("expected an empty stale snapshot")
		}
		return live, err
	})
	if err != nil || scans < 4 {
		t.Fatalf("cleanup stopped after %d scans: %v", scans, err)
	}
	if live, err := signalJob(child, sid, 0); err != nil || live {
		t.Fatal("child survived cleanup")
	}
}

func TestA5UnconfirmedExit(t *testing.T) {
	for _, tc := range []struct {
		name string
		live bool
		err  error
	}{
		{"still alive", true, nil},
		{"unknown state", false, syscall.EPERM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				err := finishJobs(func() (bool, error) { return tc.live, tc.err })
				if !errors.Is(err, os.ErrDeadlineExceeded) || (tc.err != nil && !errors.Is(err, tc.err)) {
					t.Fatalf("unconfirmed cleanup result: %v", err)
				}
			})
		})
	}
}

func TestA5ZombieIsExited(t *testing.T) {
	isolatedHome(t)
	cmd := exec.Command("/bin/true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	pid := cmd.Process.Pid
	if err := waitExit(pid); err != nil {
		t.Fatal(err)
	}
	if live, err := signalJob(pid, pid, syscall.SIGKILL); err != nil || live {
		t.Fatalf("unreaped zombie counted as live: %v", err)
	}
}

func TestA5CloseDeadlineIncludesJobScan(t *testing.T) {
	s, err := Start("/bin/sh", isolatedHome(t), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	// Stall the preliminary scan beyond the entire budget. All callers
	// must receive the same error even after the reaper eventually runs.
	s.jobsMu.Lock()
	results := make(chan error, 4)
	for range cap(results) {
		go func() { results <- s.closeWithin(50 * time.Millisecond) }()
	}
	var first error
	timer := time.After(time.Second)
	for range cap(results) {
		select {
		case err := <-results:
			if !errors.Is(err, os.ErrDeadlineExceeded) || (first != nil && first != err) {
				t.Errorf("inconsistent timeout: %v", err)
			}
			first = err
		case <-timer:
			s.jobsMu.Unlock()
			s.Close()
			t.Fatal("deadline did not cover job scan")
		}
	}
	s.jobsMu.Unlock()
	waitCode(t, s, 137)
	if s.Close() != first {
		t.Fatal("close result changed after reap")
	}
}
