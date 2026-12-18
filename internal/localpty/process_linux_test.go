package localpty

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func reportedPID(t *testing.T, line string) int {
	t.Helper()
	_, value, ok := strings.Cut(line, "pid=")
	value, _, _ = strings.Cut(value, "\r\n")
	pid, err := strconv.Atoi(value)
	if !ok || err != nil || pid <= 1 {
		t.Fatal("missing fixture PID")
	}
	return pid
}

func TestA5CloseForegroundAndBackground(t *testing.T) {
	dir := isolatedHome(t)
	if err := os.WriteFile(filepath.Join(dir, "job"), []byte(`#!/bin/sh
trap '' HUP TERM
echo pid=$$
echo "$1"
exec sleep 60
`), 0700); err != nil {
		t.Fatal(err)
	}
	other := exec.Command("/bin/cat")
	input, err := other.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	other.Stdout = &output
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if other.ProcessState == nil {
			other.Process.Kill()
			other.Wait()
		}
	}()

	a, b := interactive(t, dir), interactive(t, dir)
	send(t, a, "echo pid=$$\n")
	leader := reportedPID(t, until(t, a, "test> "))
	send(t, a, "./job BACKGROUND &\n")
	background := reportedPID(t, until(t, a, "BACKGROUND\r\n"))
	send(t, a, "./job FOREGROUND\n")
	foreground := reportedPID(t, until(t, a, "FOREGROUND\r\n"))
	var fg int32
	if err := ioctl(a.master, syscall.TIOCGPGRP, unsafe.Pointer(&fg)); err != nil || int(fg) != foreground {
		t.Fatal("job did not own foreground terminal")
	}
	for _, pid := range []int{background, foreground} {
		pgid, err := syscall.Getpgid(pid)
		member, checkErr := inSession(pid, leader)
		if err != nil || pgid == leader || checkErr != nil || !member {
			t.Fatal("job did not start in a separate process group")
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{leader, foreground, background} {
		if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			t.Fatal("closed session process still present")
		}
	}
	// A signal-zero probe would also succeed for a dead, unreaped process.
	if _, err := input.Write([]byte("alive")); err != nil {
		t.Fatal(err)
	}
	input.Close()
	if err := other.Wait(); err != nil || output.String() != "alive" {
		t.Fatal("unrelated process affected")
	}
	send(t, b, "echo SURVIVED; exit 11\n")
	if !bytes.Contains(drain(t, b), []byte("SURVIVED")) {
		t.Fatal("sibling terminal affected")
	}
	waitCode(t, b, 11)
}

func TestA5ConcurrentClose(t *testing.T) {
	dir := isolatedHome(t)
	s := interactive(t, dir)
	send(t, s, "trap '' HUP TERM; stty raw -echo; echo READY; exec sleep 60\n")
	until(t, s, "READY\n")

	var wg sync.WaitGroup
	completed := make(chan struct{}, 2)
	wg.Go(func() {
		if _, err := s.Read(make([]byte, 1)); err == nil {
			t.Error("blocked read not canceled")
		}
		completed <- struct{}{}
	})
	wg.Go(func() {
		if _, err := s.Write(make([]byte, 1<<20)); err == nil {
			t.Error("blocked write not canceled")
		}
		completed <- struct{}{}
	})
	select {
	case <-completed:
		t.Fatal("I/O finished before cancellation")
	case <-time.After(20 * time.Millisecond):
	}
	wg.Go(func() {
		for i := 0; i < 100; i++ {
			s.Resize(80+i, 24)
		}
	})
	wg.Go(func() {
		if code := s.Wait(); code != 137 {
			t.Errorf("forced shutdown exit code %d", code)
		}
	})
	for i := 0; i < 4; i++ {
		wg.Go(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent cancellation failed to finish")
	}
	if s.Resize(80, 24) == nil {
		t.Fatal("closed descriptor still usable")
	}
	waitCode(t, s, 137)
}

func TestA5NaturalExitWithBackgroundJob(t *testing.T) {
	dir := isolatedHome(t)
	s := interactive(t, dir)
	send(t, s, "trap '' HUP; sleep 60 & echo BYE; exit 17\n")
	if !bytes.Contains(drain(t, s), []byte("BYE")) {
		t.Fatal("lost output on shell exit with a live job")
	}
	waitCode(t, s, 17)
}
