package localpty

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Shell owns one PTY master and its session leader.
type Shell struct {
	master     *os.File
	leader     *os.Process
	jobsMu     sync.Mutex
	reaping    bool // protected by jobsMu
	done       chan struct{}
	code       int   // published by closing done
	cleanupErr error // published by closing done

	readMu   sync.Mutex
	draining atomic.Bool
	tail     bytes.Buffer

	once     sync.Once
	closeErr error
}

// Start runs the resolved executable directly. All three standard streams
// share the controlling terminal, so shells enter interactive mode naturally.
func Start(path, workdir string, cols, rows int) (*Shell, error) {
	if err := checkShell(path); err != nil {
		return nil, err
	}
	if err := checkDir(workdir); err != nil {
		return nil, err
	}

	// Register the nonblocking master with Go's poller so Close wakes both
	// blocked reads and writes. Never switch it back to blocking with Fd().
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	s := &Shell{master: master, done: make(chan struct{})}
	if err := s.Resize(cols, rows); err != nil {
		master.Close()
		return nil, err
	}
	slave, err := openSlave(master)
	if err != nil {
		master.Close()
		return nil, err
	}
	defer slave.Close()

	cmd := exec.Command(path)
	cmd.Dir = workdir
	cmd.Env = append(cmd.Environ(), "TERM=xterm-256color", "SHELL="+path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		master.Close()
		return nil, err
	}
	s.leader = cmd.Process
	go s.reap(cmd)
	return s, nil
}

func openSlave(master *os.File) (*os.File, error) {
	var unlock, number uint32
	if err := ioctl(master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		return nil, err
	}
	if err := ioctl(master, syscall.TIOCGPTN, unsafe.Pointer(&number)); err != nil {
		return nil, err
	}
	return os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
}

// Control pins the descriptor across concurrent Resize and Close.
func ioctl(file *os.File, request uintptr, arg unsafe.Pointer) error {
	conn, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := conn.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(arg))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return os.NewSyscallError("ioctl", errno)
	}
	return nil
}

func (s *Shell) Resize(cols, rows int) error {
	if cols < 1 || rows < 1 || cols > 65535 || rows > 65535 {
		return errors.New("invalid terminal size")
	}
	size := [4]uint16{uint16(rows), uint16(cols)} // struct winsize, pixels unset
	return ioctl(s.master, syscall.TIOCSWINSZ, unsafe.Pointer(&size))
}

// A process which left our session may still have a slave descriptor. Wake
// the current reader, then take over reading with a fixed time and byte
// budget. Wait may precede the final Read, so retain the queued bytes.
func (s *Shell) finishOutput() error {
	s.draining.Store(true)
	s.master.SetReadDeadline(time.Now())
	s.readMu.Lock()
	defer s.readMu.Unlock()
	defer s.master.Close()
	if err := s.master.SetReadDeadline(time.Now().Add(25 * time.Millisecond)); err != nil {
		if _, statErr := s.master.Stat(); errors.Is(statErr, os.ErrClosed) {
			return nil
		}
		return err
	}
	_, err := io.Copy(&s.tail, io.LimitReader(s.master, 1<<20))
	if errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}

func (s *Shell) Read(p []byte) (int, error) {
	s.readMu.Lock()
	if !s.draining.Load() {
		n, err := s.master.Read(p)
		if !errors.Is(err, os.ErrDeadlineExceeded) || !s.draining.Load() {
			s.readMu.Unlock()
			// Linux reports EIO when the last slave closes.
			if errors.Is(err, syscall.EIO) || err == io.EOF {
				s.master.Close()
				return n, io.EOF
			}
			return n, err
		}
	}
	s.readMu.Unlock()
	<-s.done
	s.readMu.Lock()
	defer s.readMu.Unlock()
	return s.tail.Read(p)
}

func (s *Shell) Write(p []byte) (int, error) {
	return s.master.Write(p)
}
