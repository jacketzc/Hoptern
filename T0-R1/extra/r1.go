package main

import (
	"bytes"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
	"hoptern.local/t0/ospty"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func pulse(ch ssh.Channel) {
	for i := 1; i <= 80; i++ {
		time.Sleep(200 * time.Millisecond)
		if _, e := fmt.Fprintf(ch, "\r\ntick%02d ", i); e != nil {
			return
		}
	}
}
func observe(p []byte) {
	log.Printf("manual input bytes=%d nonASCII=%t ctrlC=%t", len(p), bytes.IndexFunc(p, func(r rune) bool { return r > 127 }) >= 0, bytes.Contains(p, []byte{3}))
}
func verifyDrop(paths []string, z float32) {
	dir := os.Getenv("R1_DROP")
	if dir == "" {
		return
	}
	file, folder := false, false
	for _, v := range paths {
		switch filepath.Clean(v) {
		case filepath.Join(dir, "fixture.txt"):
			file = true
		case filepath.Join(dir, "folder"):
			folder = true
		}
	}
	log.Printf("zone=child zoom=%.2f fixtureFile=%t fixtureDir=%t", z, file, folder)
}

// The peer runs a fixed recipe. No received text becomes a command.
func runPTY(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	var proc *pty.PTY
	var w, h uint32
	dir, e := os.MkdirTemp("", "hoptern-r1-")
	must(e)
	defer os.RemoveAll(dir)
	path := "/bin/bash"
	env := []string{"HOME=" + dir, "TERM=xterm-256color", "PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	if runtime.GOOS == "windows" {
		path = "C:/Program Files/Git/usr/bin/bash.exe"
		env = append(env, "SystemRoot="+os.Getenv("SystemRoot"), "TEMP="+dir, "TMP="+dir)
	}
	for r := range reqs {
		ok := false
		switch r.Type {
		case "pty-req":
			var p struct {
				Term             string
				Cols, Rows, X, Y uint32
				Modes            string
			}
			ok = ssh.Unmarshal(r.Payload, &p) == nil && p.Term == "xterm-256color"
			w, h = p.Cols, p.Rows
		case "shell":
			if proc == nil && w > 0 && h > 0 {
				recipe := "for i in {1..30}; do printf 'STTY-'; stty size; sleep 0.2; done"
				if *mode == "vim" {
					recipe = "vim -Nu NONE -n -i NONE -X -Z --noplugin -c 'call setline(1, \"R1VIM\")' -c 'set mouse=a' -c 'redraw!' -c 'sleep 2' -c 'qa!' && echo VIMRETURN"
				}
				proc, e = pty.Start(pty.Options{Path: path, Args: []string{path, "--noprofile", "--norc", "-c", recipe}, Dir: dir, Env: env, Cols: int(w), Rows: int(h)})
				must(e)
				ok = true
				go io.Copy(ch, proc)
				go io.Copy(io.Discard, ch)
			}
		case "window-change":
			var p struct{ Cols, Rows, X, Y uint32 }
			if proc != nil && ssh.Unmarshal(r.Payload, &p) == nil {
				must(proc.Resize(int(p.Cols), int(p.Rows), 0, 0))
				ok = true
				log.Printf("SSH window-change cols=%d rows=%d", p.Cols, p.Rows)
			}
		}
		if r.WantReply {
			r.Reply(ok, nil)
		}
	}
	if proc != nil {
		proc.Close()
		code, _ := proc.Wait()
		log.Printf("pty child exit=%d", code)
	}
}
func sizeCycle(c *ui.Context, w *mygo.Window, t *terminal.Terminal) {
	if *mode == "vim" {
		for i := 0; i < 8; i++ {
			c.After(time.Duration(500+i*500)*time.Millisecond, func() {
				s := t.Text()
				log.Printf("vim marker=%t returned=%t", strings.Contains(s, "R1VIM"), strings.Contains(s, "VIMRETURN"))
			})
		}
		c.After(5*time.Second, func() { w.Close() })
		return
	}
	for i, fn := range []func(){func() {}, func() { w.SetSize(890, 570) }, func() { c.SetZoom(1.25) }, func() { t.SetFont(terminal.Font{Size: 24}) }} {
		c.After(time.Duration(300+i*1350)*time.Millisecond, fn)
		c.After(time.Duration(1350+i*1350)*time.Millisecond, func() {
			cols, rows := t.Size()
			last := ""
			for _, line := range strings.Split(t.Text(), "\n") {
				if j := strings.LastIndex(line, "STTY-"); j >= 0 {
					var a, b int
					if n, _ := fmt.Sscanf(line[j:], "STTY-%d %d", &a, &b); n == 2 {
						last = fmt.Sprintf("%d %d", a, b)
					}
				}
			}
			log.Printf("phase=%d client(rows cols)=%d %d stty=%q match=%t", i, rows, cols, last, last == fmt.Sprintf("%d %d", rows, cols))
		})
	}
	c.After(10*time.Second, func() { w.Close() })
}
