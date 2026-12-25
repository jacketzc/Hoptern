package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern"
	"github.com/jacketzc/Hoptern/internal/storage"
)

const projectHome = "https://github.com/jacketzc/Hoptern"

func (a *app) logDir() string { return filepath.Join(a.storageDir(), "logs") }

// Only process lifecycle events enter the application log. Keep the latest
// 512 events and bound the old file before reading it, even after corruption.
func (a *app) logLifecycle(start bool) error {
	dir := a.logDir()
	if err := privateEditDir(dir); err != nil {
		return err
	}
	name := filepath.Join(dir, "application.log")
	var previous []byte
	if f, err := openLocalEntry(name, false); err == nil {
		if st, err := f.Stat(); err == nil && st.Mode().IsRegular() && st.Size() <= 64<<10 {
			previous, _ = io.ReadAll(io.LimitReader(f, 64<<10))
		}
		f.Close()
	}
	event := "start"
	if !start {
		event = "exit"
		if a.shutdownErr != nil {
			event = "incomplete shutdown"
		}
	}
	line := fmt.Sprintf("%s %s %s %s\n", time.Now().UTC().Format(time.RFC3339), hoptern.Version(), runtime.GOOS, event)
	if len(previous)+len(line) > 64<<10 {
		previous = nil
	}
	if n := bytes.Count(previous, []byte{'\n'}); n >= 512 {
		for ; n >= 512; n-- {
			previous = previous[bytes.IndexByte(previous, '\n')+1:]
		}
	}
	return storage.Write(name, append(previous, line...))
}

// The read tap is per shell. A slow or failed disk must not stall the PTY.
// Stop recording on overflow, flush accepted blocks and report the failure.
type loggedStream struct {
	terminalStream
	readCycle atomic.Uint64
	mu        sync.Mutex
	sink      *sessionLog
}

type sessionLog struct {
	blocks   chan []byte
	overflow bool // published by closing blocks
}

func (s *loggedStream) Read(p []byte) (int, error) {
	// By the next read MyGo has applied the preceding bytes to its grid.
	// Find can notice even a partial line without retaining stream data.
	s.readCycle.Add(1)
	n, err := s.terminalStream.Read(p)
	if n > 0 {
		s.mu.Lock()
		if log := s.sink; log != nil && !log.overflow {
			select {
			case log.blocks <- bytes.Clone(p[:n]):
			default:
				log.overflow = true
				close(log.blocks)
			}
		}
		s.mu.Unlock()
	}
	return n, err
}

// An old asynchronous write failure cannot turn off a newer recording.
func (s *loggedStream) stopIf(expected *sessionLog) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if expected != nil && s.sink != expected {
		return false
	}
	if s.sink != nil && !s.sink.overflow {
		close(s.sink.blocks)
	}
	s.sink = nil
	return true
}

func (s *loggedStream) begin() *sessionLog {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sink = &sessionLog{blocks: make(chan []byte, 32)}
	return s.sink
}

func (log *sessionLog) drain(out io.WriteCloser) error {
	for p := range log.blocks {
		if _, err := out.Write(p); err != nil {
			out.Close()
			return err
		}
	}
	err := out.Close()
	if log.overflow {
		return io.ErrShortWrite
	}
	return err
}

func (t *tab) stopRecording() {
	if t.output != nil {
		t.output.stopIf(nil)
		t.recording.Set(false)
	}
}

func (a *app) recordingMenu(m *ui.Menu, t *tab) {
	if t.output == nil || t.failed.Peek() {
		return
	}
	if t.recording.Peek() {
		m.Item(a.tr("停止会话日志", "Stop session log")).OnClick(t.stopRecording)
		return
	}
	m.Item(a.tr("开始会话日志…", "Start session log…")).OnClick(func() {
		a.ask(a.tr("将明文保存此终端之后的输出，包括回显命令和可能的敏感内容。日志需手动删除。", "Save subsequent terminal output in plain text? Echoed commands and sensitive data may appear. Delete these files manually.")+"\n"+a.logDir(), a.tr("开始记录", "Start logging"), func() {
			if t.failed.Peek() || !slices.Contains(a.tabs, t) || t.recording.Peek() {
				return
			}
			t.recording.Set(true)
			sink := t.output.begin()
			a.jobs.Go(func() {
				err := privateEditDir(a.logDir())
				var f *os.File
				if err == nil {
					f, err = os.CreateTemp(a.logDir(), "session-*.log")
				}
				if err == nil {
					err = sink.drain(f)
				}
				if err != nil {
					a.post(func() {
						if t.output.stopIf(sink) {
							t.recording.Set(false)
						}
						a.notice.Set(failure(a.tr("会话日志写入失败，已停止", "Session log write failed. Recording stopped.")))
					})
				}
			})
		}, nil)
	})
}

func (a *app) helpMenu(m *ui.Menu) {
	open := func(target string, url bool) func() {
		return func() {
			a.jobs.Go(func() {
				var err error
				if url {
					err = mygo.Shell.OpenExternal(target)
				} else {
					err = mygo.Shell.OpenPath(target)
				}
				if err != nil {
					a.post(func() { a.notice.Set(failure(a.tr("无法打开", "Could not open") + " · " + target)) })
				}
			})
		}
	}
	m.Item(a.tr("日志目录", "Log folder")).OnClick(open(a.logDir(), false))
	m.Item(a.tr("配置目录", "Configuration folder")).OnClick(open(a.dir, false))
	m.Separator()
	m.Item(a.tr("项目主页", "Project home")).OnClick(open(projectHome, true))
	m.Item(a.tr("反馈问题", "Report an issue")).OnClick(open(projectHome+"/issues/new", true))
	m.Item(a.tr("检查更新…", "Check for updates…")).OnClick(a.checkForUpdates)
	m.Item(a.tr("关于 Hoptern", "About Hoptern")).OnClick(func() {
		a.show(&dialog{buttonsOnly: true, build: func() {
			icon("hoptern", 40)
			ui.Text("Hoptern   v" + hoptern.Version() + "   ·   " + runtime.GOOS + " / " + runtime.GOARCH)
			ui.Text(projectHome)
			ui.Text(a.tr("项目未声明单独许可。第三方许可见随附的 LICENSES.txt。", "No separate project license declared. See LICENSES.txt for third-party licenses."))
			if exe, err := os.Executable(); err == nil {
				ui.Button(a.tr("第三方许可", "Third-party licenses")).OnClick(open(filepath.Join(filepath.Dir(exe), "LICENSES.txt"), false))
			}
			ui.Button(a.tr("关闭", "Close")).OnClick(a.finish).Focus()
		}})
	})
}
