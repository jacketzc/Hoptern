package main

import (
	"bytes"
	"crypto/sha256"
	"flag"
	"fmt"
	"github.com/egoist/mygo/plugins/terminal"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

var mode = flag.String("mode", "check", "check, cycle, manual, idle, one, twenty, table")

func main() {
	flag.Parse()
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	// Never fall back to the plugin's developer-mode downloader.
	p, e := os.Executable()
	must(e)
	name, want := "libghostty-vt.so", "9dcd8af0de67778a561f436cb673a9fb1738be8fa00849dad49606baed1e57d7"
	if runtime.GOOS == "windows" {
		name, want = "ghostty-vt.dll", "53e8e2dd979702e8f2c48107af19be5a76efc2e88eb7cf1097218e899665da41"
	}
	lib := filepath.Join(filepath.Dir(p), name)
	b, e := os.ReadFile(lib)
	must(e)
	if fmt.Sprintf("%x", sha256.Sum256(b)) != want {
		panic("library digest mismatch")
	}
	must(os.Setenv("MYGO_GHOSTTY_VT", lib))
	log.Printf("mode=%s os=%s arch=%s", *mode, runtime.GOOS, runtime.GOARCH)
	must(terminal.Load())
	if *mode == "check" {
		check()
		return
	}
	desktop()
}
func waitFor(t *terminal.Terminal, want string) {
	until := time.Now().Add(3 * time.Second)
	for !strings.Contains(t.Text(), want) {
		if time.Now().After(until) {
			panic("missing fixture marker " + want)
		}
		time.Sleep(time.Millisecond)
	}
}
func check() {
	h := startHost()
	defer h.stop()
	t := h.open()
	defer t.Close()
	waitFor(t, "PTY-80x24")
	waitFor(t, "中文")
	t.Send([]byte("echo\x03"))
	waitFor(t, "echo^C")
	t.Resize(115, 37)
	waitFor(t, "SIZE-115x37")
	log.Print("SSH echo ctrl-c PTY resize and UTF8 markers verified")
	t.Feed([]byte("\033[?1049h\033[H\033[31mALT"))
	waitFor(t, "ALT")
	t.Feed([]byte("\033[?1049l"))
	waitFor(t, "echo^C")
	log.Print("alternate screen roundtrip verified")
	a, b := net.Pipe()
	defer b.Close()
	clip, e := terminal.New(terminal.Options{Conn: a, ClipboardRead: terminal.ClipboardDeny, NoClipboardWrite: true})
	must(e)
	defer clip.Close()
	clip.Feed([]byte("\033]52;c;?\007"))
	must(b.SetReadDeadline(time.Now().Add(3 * time.Second)))
	buf := make([]byte, 256)
	n, e := b.Read(buf)
	must(e)
	if !bytes.Equal(buf[:n], []byte("\033]52;c;\033\\")) && !bytes.Equal(buf[:n], []byte("\033]52;c;\007")) {
		panic("unexpected OSC52 reply")
	}
	log.Print("OSC52 read returned empty")
	var tabs []*terminal.Terminal
	for i := 0; i < 19; i++ {
		u := h.open()
		tabs = append(tabs, u)
		u.Send([]byte(fmt.Sprintf("tab-%02d", i)))
	}
	for i, u := range tabs {
		waitFor(u, fmt.Sprintf("tab-%02d", i))
		u.Close()
	}
	t.Send([]byte("survived"))
	waitFor(t, "survived")
	log.Print("20 concurrent channels, 19 peer closes, survivor echoed")
	for i := 1; i <= 100; i++ {
		u := h.open()
		waitFor(u, "PTY-80x24")
		u.Close()
		select {
		case <-u.Done():
		case <-time.After(3 * time.Second):
			panic("close timeout")
		}
		if i%20 == 0 {
			runtime.GC()
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			log.Printf("cycles=%d heapAlloc=%d goroutines=%d", i, m.HeapAlloc, runtime.NumGoroutine())
		}
	}
}
func rows() []string {
	start := time.Now()
	list := make([]string, 100000)
	for i := range list {
		list[i] = fmt.Sprintf("item-%06d", len(list)-1-i)
	}
	slices.Sort(list)
	count := 0
	for _, v := range list {
		if strings.HasPrefix(v, "item-09") {
			count++
		}
	}
	if count != 10000 {
		panic("filter")
	}
	log.Printf("rows=%d filtered=%d generate_sort_filter=%v", len(list), count, time.Since(start))
	return list
}
