package netprobe

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"fmt"
	"golang.org/x/crypto/ssh"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var unavailable = errors.New("fixture prefix unreadable")

type unreadable struct{ reader }

func (unreadable) ReadAt([]byte, int64) (int, error) { return 0, unavailable }
func TestUnknownPrefix(t *testing.T) {
	for _, direction := range []string{"upload", "download"} {
		t.Run(direction, func(t *testing.T) {
			local, remote := tempDisk(t), tempDisk(t)
			src, dst := local, remote
			if direction == "download" {
				src, dst = remote, local
			}
			check(t, src.WriteFile(source, []byte("123456"), 0600))
			check(t, dst.WriteFile(partial, []byte("123"), 0600))
			check(t, dst.WriteFile(final, []byte("original"), 0600))
			f := files(t, newKeys(t).open(t), remote)
			a := transfer{buf: make([]byte, block), id: identity{direction: direction, stage: partial, src: source, dst: final}}
			var e error
			if direction == "upload" {
				a.src, e = local.Open(source)
				check(t, e)
				a.tmp, e = f.Open(partial)
			} else {
				a.src, e = f.Open(source)
				check(t, e)
				a.tmp, e = local.Open(partial)
			}
			check(t, e)
			defer a.src.Close()
			defer a.tmp.Close()
			st, e := a.src.Stat()
			check(t, e)
			cp := checkpoint{id: a.id, offset: 3, bytes: 6, mtime: st.ModTime().Unix(), prefix: sha256.Sum256([]byte("123"))}
			check(t, a.resume(cp))
			for _, side := range []string{"source", "stage"} {
				b := a
				if side == "source" {
					b.src = unreadable{b.src}
				} else {
					b.tmp = unreadable{b.tmp}
				}
				if !errors.Is(b.resume(cp), unavailable) {
					t.Fatal("unconfirmed prefix accepted")
				}
				for name, want := range map[string]string{final: "original", partial: "123"} {
					data, e := dst.ReadFile(name)
					check(t, e)
					if string(data) != want {
						t.Fatal("destination changed")
					}
				}
				t.Logf("ReadAt fault=%s refused, stage and occupied final unchanged", side)
			}
		})
	}
}

// Pause the original fixture while its two-way relays are still live.
func exitBarrier(l, target *net.TCPListener) {
	if os.Getenv("HOPTERN_R1_CHILD") != "yes" {
		return
	}
	fmt.Printf("ACTIVE %d %d\n", port(l), port(target))
	var control string
	if _, e := fmt.Fscanln(os.Stdin, &control); e != nil || control != "EXIT" {
		panic("missing shutdown signal")
	}
}
func TestProcessExit(t *testing.T) {
	for _, kind := range []string{"local", "remote", "socks5"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			exe, e := os.Executable()
			check(t, e)
			cmd := exec.CommandContext(ctx, exe, "-test.v", "-test.run=^TestV16$/^"+kind+"$/^stop$")
			cmd.Env = append(os.Environ(), "HOPTERN_R1_CHILD=yes")
			in, e := cmd.StdinPipe()
			check(t, e)
			out, e := cmd.StdoutPipe()
			check(t, e)
			check(t, cmd.Start())
			scan := bufio.NewScanner(out)
			var a, b int
			observed := false
			for scan.Scan() {
				s := scan.Text()
				if strings.HasPrefix(s, "ACTIVE ") {
					_, e := fmt.Sscanf(s, "ACTIVE %d %d", &a, &b)
					check(t, e)
					if a < 1 || b < 1 || a == b {
						t.Fatal("bad fixture ports")
					}
					_, e = io.WriteString(in, "EXIT\n")
					check(t, e)
					check(t, in.Close())
				}
				if strings.Contains(s, "four relays joined") {
					observed = true
				}
			}
			check(t, scan.Err())
			check(t, cmd.Wait())
			if a == 0 || !observed {
				t.Fatal("missing child observation")
			}
			for _, p := range []int{a, b} {
				l, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p})
				check(t, e)
				check(t, l.Close())
			}
			t.Logf("active listener=%d endpoint=%d EXIT -> child observed two EOFs and joined relays; exit=0 parent rebound both", a, b)
		})
	}
}

// Use the bundled Git for Windows OpenSSH agent or /usr/bin on Linux.
// An ephemeral random key is passed via stdin, never saved to a file.
func TestIsolatedAgent(t *testing.T) {
	dir := t.TempDir()
	base := "/usr/bin"
	sh := "/usr/bin/bash"
	if runtime.GOOS == "windows" {
		base = "C:/Program Files/Git/usr/bin"
		sh = base + "/bash.exe"
	}
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	check(t, e)
	blob, e := ssh.MarshalPrivateKey(priv, "r1-fixture")
	check(t, e)
	p, e := ssh.NewPublicKey(pub)
	check(t, e)
	check(t, os.WriteFile(filepath.Join(dir, "fixture.pub"), ssh.MarshalAuthorizedKey(p), 0600))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	script := "set -eu\n" +
		"export HOME=$PWD SSH_AUTH_SOCK=$PWD/r1.sock PATH=/usr/bin:/bin\n" +
		"test ! -e \"$SSH_AUTH_SOCK\"\n" +
		"ssh-agent -D -a \"$SSH_AUTH_SOCK\" </dev/null >/dev/null & pid=$!\n" +
		"trap 'kill \"$pid\" 2>/dev/null || :; wait \"$pid\" || :' EXIT\n" +
		"for i in {1..40}; do test -S \"$SSH_AUTH_SOCK\" && break; sleep .1; done\n" +
		"test -S \"$SSH_AUTH_SOCK\"\n" +
		"ssh-add - >/dev/null 2>&1\nssh-add -T fixture.pub\nssh-add -d fixture.pub >/dev/null 2>&1\n" +
		"rc=0; ssh-add -l >/dev/null || rc=$?; test \"$rc\" = 1\n"
	cmd := exec.CommandContext(ctx, sh, "--noprofile", "--norc", "-c", script)
	cmd.Env = []string{"PATH=" + base, "SystemRoot=" + os.Getenv("SystemRoot"), "HOME=" + dir, "TEMP=" + dir, "TMP=" + dir, "LANG=C"}
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(pem.EncodeToMemory(blob))
	check(t, cmd.Run())
	if _, e := os.Stat(filepath.Join(dir, "r1.sock")); !os.IsNotExist(e) {
		t.Fatal("agent socket remains")
	}
	t.Log("separate OpenSSH agent: loaded one generated key, verified signature, removed key, empty list, socket gone")
}
