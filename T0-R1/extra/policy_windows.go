package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
)

// Run in a separate executable with echo.go and r1.go. No OS clipboard
// contents are fetched. The sequence counter alone observes writes.
var probeMode = "policy"
var mode = &probeMode
var replies atomic.Int32

func (s *stream) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("\033]52;")) {
		if !bytes.Equal(p, []byte("\033]52;c;\007")) && !bytes.Equal(p, []byte("\033]52;c;\033\\")) {
			panic("unexpected response")
		}
		log.Printf("exact empty reply BEL=%t", p[len(p)-1] == 7)
		replies.Add(1)
	}
	return s.WriteCloser.Write(p)
}
func main() {
	exe, e := os.Executable()
	must(e)
	lib := filepath.Join(filepath.Dir(exe), "ghostty-vt.dll")
	b, e := os.ReadFile(lib)
	must(e)
	if fmt.Sprintf("%x", sha256.Sum256(b)) != "53e8e2dd979702e8f2c48107af19be5a76efc2e88eb7cf1097218e899665da41" {
		panic("digest")
	}
	must(os.Setenv("MYGO_GHOSTTY_VT", lib))
	seq := syscall.NewLazyDLL("user32.dll").NewProc("GetClipboardSequenceNumber")
	h := startHost()
	defer h.stop()
	term := h.open()
	defer term.Close()
	var w *mygo.Window
	var before uintptr
	var passed bool
	mygo.App.WhenReady(func() {
		w = mygo.NewWindow(mygo.WindowOptions{Title: "R1 policy", Width: 640, Height: 360, Content: ui.View(func() {
			c := ui.Current()
			terminal.View(term).Style(s.Width(s.Fill), s.Height(s.Fill))
			c.After(600*time.Millisecond, func() {
				before, _, _ = seq.Call()
				term.Feed([]byte("\033]52;c;UjE=\007\033]52;c;?\007"))
			})
			c.After(1800*time.Millisecond, func() {
				after, _, _ := seq.Call()
				empty := replies.Load() == 1
				same := before != 0 && before == after
				log.Printf("OSC52 deny empty read response=%t clipboard sequence unchanged=%t", empty, same)
				passed = empty && same
				w.Close()
			})
		})})
		w.OnClosed(func() { mygo.App.Quit() })
	})
	must(mygo.App.Run())
	if !passed {
		panic("policy observation incomplete")
	}
}
