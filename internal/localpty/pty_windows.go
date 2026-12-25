package localpty

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Shell owns the console and a private job containing the shell and descendants.
type Shell struct {
	in, out   *os.File
	consoleMu sync.Mutex
	console   windows.Handle
	job       windows.Handle
	stop      sync.Once
	jobErr    error

	readMu     sync.Mutex
	tail       bytes.Buffer
	drained    bool
	done       chan struct{}
	code       int
	cleanupErr error
}

func size(cols, rows int) (windows.Coord, error) {
	if cols < 1 || rows < 1 || cols > 32767 || rows > 32767 {
		return windows.Coord{}, errors.New("invalid terminal size")
	}
	return windows.Coord{X: int16(cols), Y: int16(rows)}, nil
}

func start(path string, args []string, dir string, cols, rows int) (*Shell, error) {
	return startWithEnv(path, args, dir, cols, rows, nil)
}

func startWithEnv(path string, args []string, dir string, cols, rows int, env *uint16) (*Shell, error) {
	dims, err := size(cols, rows)
	if err != nil {
		return nil, err
	}
	if err := windows.NewLazySystemDLL("kernel32.dll").NewProc("CreatePseudoConsole").Find(); err != nil {
		return nil, fmt.Errorf("ConPTY unavailable: %w", err)
	}

	// ConPTY needs synchronous pipes. None of the four handles may be
	// inherited by another tab or by a concurrently started subprocess.
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(inR)
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		windows.CloseHandle(inW)
		return nil, err
	}
	defer windows.CloseHandle(outW)
	s := &Shell{
		in:   os.NewFile(uintptr(inW), "ConPTY input"),
		out:  os.NewFile(uintptr(outR), "ConPTY output"),
		done: make(chan struct{}),
	}
	if err := windows.CreatePseudoConsole(dims, inR, outW, 0, &s.console); err != nil {
		s.in.Close()
		s.out.Close()
		return nil, fmt.Errorf("CreatePseudoConsole: %w", err)
	}
	process, err := s.spawn(path, args, dir, env)
	if err != nil {
		s.in.Close()
		s.out.Close()
		windows.ClosePseudoConsole(s.console)
		if s.job != 0 {
			windows.CloseHandle(s.job)
		}
		return nil, fmt.Errorf("starting local shell: %w", err)
	}
	go s.reap(process)
	return s, nil
}

func (s *Shell) spawn(path string, args []string, dir string, env *uint16) (windows.Handle, error) {
	exe, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{path}, args...)))
	if err != nil {
		return 0, err
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}

	s.job, err = windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(s.job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return 0, err
	}

	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return 0, err
	}
	defer attrs.Delete()
	// The HPCON attribute takes the opaque pointer itself, unlike JOB_LIST
	// which takes the address of an array of handles.
	console := *(*unsafe.Pointer)(unsafe.Pointer(&s.console))
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, console, unsafe.Sizeof(s.console)); err != nil {
		return 0, err
	}
	// Bind atomically at creation, before the shell can start any children.
	const procThreadAttributeJobList = 0x0002000D
	if err := attrs.Update(procThreadAttributeJobList, unsafe.Pointer(&s.job), unsafe.Sizeof(s.job)); err != nil {
		return 0, err
	}

	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Use the console's streams even when Hoptern's own stdio is redirected.
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = windows.InvalidHandle, windows.InvalidHandle, windows.InvalidHandle
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(exe, line, nil, nil, false,
		windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT, env, cwd, &si.StartupInfo, &pi); err != nil {
		return 0, err
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

func (s *Shell) Resize(cols, rows int) error {
	dims, err := size(cols, rows)
	if err != nil {
		return err
	}
	s.consoleMu.Lock()
	defer s.consoleMu.Unlock()
	if s.console == 0 {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(s.console, dims)
}

func (s *Shell) Read(p []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if s.drained {
		return s.tail.Read(p)
	}
	return s.out.Read(p)
}

func (s *Shell) Write(p []byte) (int, error) { return s.in.Write(p) }

func (s *Shell) stopJob() {
	s.stop.Do(func() { s.jobErr = windows.CloseHandle(s.job) })
}

func (s *Shell) reap(process windows.Handle) {
	var exit uint32
	_, err := windows.WaitForSingleObject(process, windows.INFINITE)
	if err == nil {
		err = windows.GetExitCodeProcess(process, &exit)
	}
	windows.CloseHandle(process)
	s.code = int(exit)
	if err != nil {
		s.code = -1
	}
	s.stopJob()

	// Before Windows 11 24H2 ClosePseudoConsole can block until all output
	// is read. Keep draining even if the caller waits before its last Read.
	finished := make(chan error, 1)
	go func() {
		s.readMu.Lock()
		defer s.readMu.Unlock()
		_, err := io.Copy(&s.tail, io.LimitReader(s.out, 1<<20))
		if err == nil {
			_, err = io.Copy(io.Discard, s.out)
		}
		s.drained = true
		finished <- errors.Join(err, s.out.Close())
	}()
	s.consoleMu.Lock()
	console := s.console
	s.console = 0
	s.consoleMu.Unlock()
	windows.ClosePseudoConsole(console)
	s.cleanupErr = errors.Join(err, s.jobErr, s.in.Close(), <-finished)
	close(s.done)
}

// Wait returns the exit code and is safe to call repeatedly.
func (s *Shell) Wait() int {
	<-s.done
	return s.code
}

func (s *Shell) Close() error {
	s.stopJob()
	select {
	case <-s.done:
		return s.cleanupErr
	case <-time.After(1500 * time.Millisecond):
		return fmt.Errorf("stopping local shell: %w", os.ErrDeadlineExceeded)
	}
}
