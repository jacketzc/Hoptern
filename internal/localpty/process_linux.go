package localpty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// Wait may be called repeatedly. Drain Read through EOF on natural exit.
// A signal is reported using the shell convention of 128 + signal.
func (s *Shell) Wait() int {
	<-s.done
	return s.code
}

// Close cancels I/O and waits for cleanup. Even if the kernel cannot finish
// killing a task promptly, the reaper keeps waiting.
func (s *Shell) Close() error {
	return s.closeWithin(1500 * time.Millisecond)
}

func (s *Shell) closeWithin(budget time.Duration) error {
	s.once.Do(func() {
		// Cover even a stalled /proc walk or a contended jobsMu. The
		// worker continues cleanup if the caller's deadline expires.
		deadline := time.NewTimer(budget)
		defer deadline.Stop()
		stopped := make(chan struct{})
		go func() {
			s.master.SetDeadline(time.Now())
			s.stopJobs()
			s.master.Close()
			s.leader.Signal(syscall.SIGHUP)
			select {
			case <-s.done:
			case <-time.After(250 * time.Millisecond):
				s.leader.Kill()
				<-s.done
			}
			close(stopped)
		}()
		select {
		case <-stopped:
			s.closeErr = s.cleanupErr
		case <-deadline.C:
			s.leader.Kill()
			s.closeErr = fmt.Errorf("stopping local shell: %w", os.ErrDeadlineExceeded)
		}
	})
	return s.closeErr
}

// Let the shell reap its jobs while it still owns the terminal. The
// reaper makes a final pass and reports any persistent cleanup errors.
func (s *Shell) stopJobs() {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	if s.reaping {
		return
	}
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGKILL} {
		if live, _ := signalJobs(s.leader.Pid, sig); !live {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *Shell) reap(cmd *exec.Cmd) {
	err := waitExit(s.leader.Pid)
	s.jobsMu.Lock()
	s.reaping = true
	s.jobsMu.Unlock()

	if err == nil {
		err = finishJobs(func() (bool, error) {
			return signalJobs(s.leader.Pid, syscall.SIGKILL)
		})
	}
	cmd.Wait()
	s.cleanupErr = errors.Join(err, s.finishOutput())
	s.code = cmd.ProcessState.ExitCode()
	if cmd.ProcessState != nil {
		if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signaled() {
			s.code = 128 + int(status.Signal())
		}
	}
	close(s.done)
}

// A parent can fork after a /proc snapshot and disappear before getsid.
// Require consecutive clean scans, including after the last signal.
func finishJobs(scan func() (live bool, err error)) error {
	deadline := time.Now().Add(150 * time.Millisecond)
	empty := 0
	for {
		live, err := scan()
		if time.Now().After(deadline) {
			return errors.Join(fmt.Errorf("confirming local job exit: %w", os.ErrDeadlineExceeded), err)
		}
		if live || err != nil {
			empty = 0
		} else {
			empty++
			if empty == 2 {
				return nil
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Observe exit without reaping. Until cmd.Wait the leader's PID (and thus
// our private session ID) cannot be reused. Only reap calls cmd.Wait.
func waitExit(pid int) error {
	const pPID = 1
	for {
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid), 0,
			syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		switch errno {
		case syscall.EINTR:
			continue
		case 0:
			return nil
		default:
			return os.NewSyscallError("waitid", errno)
		}
	}
}

func inSession(pid, sid int) (bool, error) {
	id, _, errno := syscall.Syscall(syscall.SYS_GETSID, uintptr(pid), 0, 0)
	if errno != 0 && errno != syscall.ESRCH {
		return false, os.NewSyscallError("getsid", errno)
	}
	return errno == 0 && int(id) == sid, nil
}

// A pidfd becomes readable on exit, even while the job is still a zombie.
// Sending a signal (including signal zero) cannot make this distinction.
func exited(fd uintptr) (bool, error) {
	const pollIn, pollHup = 0x01, 0x10
	poll := struct {
		fd              int32
		events, revents int16
	}{fd: int32(fd), events: pollIn}
	var zero syscall.Timespec
	_, _, errno := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&poll)), 1,
		uintptr(unsafe.Pointer(&zero)), 0, 0, 0)
	if errno != 0 {
		return false, os.NewSyscallError("ppoll", errno)
	}
	if poll.revents & ^int16(pollIn|pollHup) != 0 {
		return false, errors.New("unexpected pidfd poll result")
	}
	return poll.revents != 0, nil
}

// Enumerate only PIDs. A foreground PGID can change or disappear at any
// instant. Never signal a numeric group or a PID from a stale snapshot.
func signalJobs(sid int, sig syscall.Signal) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	return signalSnapshot(entries, sid, sig)
}

func signalSnapshot(entries []os.DirEntry, sid int, sig syscall.Signal) (bool, error) {
	var failure error
	live := false
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 || pid == sid {
			continue
		}
		member, err := inSession(pid, sid)
		if err != nil {
			failure = err
		}
		if !member {
			continue
		}
		running, err := signalJob(pid, sid, sig)
		if err != nil {
			failure = err
		}
		live = live || running
	}
	return live, failure
}

// Recheck session membership after obtaining a pidfd. Never fall back to
// a numeric PID if the handle or its exit state is unavailable.
func signalJob(pid, sid int, sig syscall.Signal) (live bool, err error) {
	job, err := os.FindProcess(pid)
	if err != nil {
		return false, err
	}
	defer job.Release()
	handleErr := job.WithHandle(func(fd uintptr) {
		var member, dead bool
		member, err = inSession(pid, sid)
		if !member {
			return
		}
		dead, err = exited(fd)
		if err == nil && !dead {
			live = true
			err = job.Signal(sig)
		}
	})
	if handleErr != nil {
		member, checkErr := inSession(pid, sid)
		if !member {
			return false, checkErr
		}
		return false, handleErr
	}
	return live, err
}
