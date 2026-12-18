package localpty

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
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
	s.once.Do(func() {
		s.master.SetDeadline(time.Now())
		s.stopJobs()
		s.master.Close()
		s.leader.Signal(syscall.SIGHUP)
		select {
		case <-s.done:
		case <-time.After(250 * time.Millisecond):
			s.leader.Kill()
			select {
			case <-s.done:
			case <-time.After(time.Second):
				s.closeErr = errors.New("timed out stopping local shell")
				return
			}
		}
		s.closeErr = s.cleanupErr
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
		if sent, _ := signalJobs(s.leader.Pid, sig); !sent {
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

	// A background job can keep the slave open after a natural shell exit.
	// Leave the master open for the reader, even when Wait returns first.
	if err == nil {
		err = finishJobs(s.leader.Pid)
	}
	s.cleanupErr = err
	cmd.Wait()
	s.code = cmd.ProcessState.ExitCode()
	if cmd.ProcessState != nil {
		if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signaled() {
			s.code = 128 + int(status.Signal())
		}
	}
	close(s.done)
}

func finishJobs(sid int) error {
	deadline := time.Now().Add(150 * time.Millisecond)
	for {
		sent, err := signalJobs(sid, syscall.SIGKILL)
		if !sent || time.Now().After(deadline) {
			return err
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

func inSession(pid, sid int) bool {
	id, _, errno := syscall.Syscall(syscall.SYS_GETSID, uintptr(pid), 0, 0)
	return errno == 0 && int(id) == sid
}

// Enumerate only PIDs. A foreground PGID can change or disappear at any
// instant. Never signal a numeric group or a PID from a stale snapshot.
func signalJobs(sid int, sig syscall.Signal) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	var failure error
	sent := false
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 || pid == sid || !inSession(pid, sid) {
			continue
		}
		job, err := os.FindProcess(pid)
		if err != nil {
			failure = err
			continue
		}
		// Require a pidfd and recheck session membership after acquiring it.
		// If the PID is recycled after this check, Signal still addresses
		// the original process. Fail closed when pidfds are unavailable.
		handleErr := job.WithHandle(func(uintptr) {
			if inSession(pid, sid) {
				err = job.Signal(sig)
				if err == nil {
					sent = true
				}
			}
		})
		job.Release()
		if handleErr != nil && inSession(pid, sid) {
			failure = handleErr
		} else if err != nil && !errors.Is(err, os.ErrProcessDone) {
			failure = err
		}
	}
	return sent, failure
}
