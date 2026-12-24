//go:build hoptern_enter_probe

package main

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

// Run with the verified MYGO_GHOSTTY_VT and an isolated test process:
//
//	go test -tags mygo_noinspector,hoptern_enter_probe -count=1 -v -run '^TestTerminalEnterWin32$' ./cmd/hoptern
//
// MyGo requires App.Run on the original main thread. Send the messages
// directly to our own hidden window and its surface. No physical input,
// clipboard operation, visible popup, shell or global keyboard hook.
var enterWin32Err error

func TestMain(m *testing.M) {
	enterWin32Err = runEnterWin32()
	os.Exit(m.Run())
}

func TestTerminalEnterWin32(t *testing.T) {
	if enterWin32Err != nil {
		t.Fatal(enterWin32Err)
	}
}

func runEnterWin32() error {
	b, err := os.ReadFile(os.Getenv("MYGO_GHOSTTY_VT"))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != nativeDigest {
		return errors.New("missing or unverified terminal library")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	defer conn.Close()
	term, err := terminal.New(terminal.Options{Conn: conn, NoClipboardWrite: true, ClipboardRead: terminal.ClipboardDeny})
	if err != nil {
		return err
	}
	defer term.Close()
	term.Feed([]byte("\x1b[>11u"))
	a := &app{}
	keys := &a.terminalEnter
	copyNext := false
	result := errors.New("hidden surface did not draw")
	mygo.App.WhenReady(func() {
		a.w = mygo.NewWindow(mygo.WindowOptions{Hidden: true, SkipTaskbar: true, Content: ui.View(func() {
			keys.watchWindow(ui.Current())
			terminal.View(term).OnKey(func(e ui.KeyEvent) bool {
				key := enterFor(e.Key, e.Code)
				if copyNext && key != 0 && !e.Repeat {
					// Stub only the initial clipboard decision.
					copyNext = false
					keys.held, keys.text = key, key
					return true
				}
				return false
			}).Focus()
		})})
		a.watchNativeEnter()
		a.w.OnReadyToShow(func() {
			result = a.probeEnterMessages(term, peer, &copyNext)
			a.w.Destroy()
			mygo.App.Quit()
		})
	})
	timeout := time.AfterFunc(15*time.Second, mygo.App.Quit)
	defer timeout.Stop()
	if err := mygo.App.Run(); err != nil {
		return err
	}
	return result
}

func (a *app) probeEnterMessages(term *terminal.Terminal, peer net.Conn, copyNext *bool) error {
	hwnd := a.w.NativeHandle()
	if hwnd == 0 || a.w.IsVisible() || a.terminalEnter.inMenu == nil {
		return errors.New("missing hidden MyGo window or menu state")
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	class, _ := windows.UTF16PtrFromString("MyGoSurface")
	child, _, _ := user32.NewProc("FindWindowExW").Call(hwnd, 0, uintptr(unsafe.Pointer(class)), 0)
	var pid uint32
	if child == 0 {
		return errors.New("missing MyGo surface")
	}
	if _, err := windows.GetWindowThreadProcessId(windows.HWND(child), &pid); err != nil || pid != uint32(os.Getpid()) {
		return errors.New("unexpected surface owner")
	}
	send := user32.NewProc("SendMessageW")
	const down, up, enterMenu, exitMenu = 0x100, 0x101, 0x211, 0x212
	const setFocus, killFocus = 7, 8
	const vkReturn, repeat, released = 0x0d, 1 << 30, 3 << 30
	reader := bufio.NewReader(peer)
	delta := func() (string, error) {
		term.Send([]byte{0})
		if err := peer.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			return "", err
		}
		b, err := reader.ReadString(0)
		if err != nil {
			return "", err
		}
		return b[:len(b)-1], nil
	}
	for _, key := range []enterKey{mainEnter, keypadEnter} {
		lp := uintptr(1 | 0x1c<<16)
		if key == keypadEnter {
			lp |= 1 << 24
		}
		tap := func() (string, error) {
			send.Call(child, down, vkReturn, lp)
			send.Call(child, up, vkReturn, lp|released)
			return delta()
		}
		control, err := tap()
		if err != nil || control == "" {
			return errors.New("missing Enter control")
		}
		for _, tc := range []struct{ blur, resume bool }{{false, true}, {true, true}, {false, false}, {true, false}} {
			*copyNext = true
			send.Call(child, down, vkReturn, lp)
			send.Call(hwnd, enterMenu, 1, 0)
			lift := a.terminalEnter.lifted
			send.Call(hwnd, exitMenu, 1, 0)
			if lift != key || a.terminalEnter.inMenu() {
				return errors.New("native menu lift missing")
			}
			if tc.blur {
				send.Call(child, killFocus, 0, 0)
				send.Call(child, setFocus, 0, 0)
			}
			if tc.resume {
				send.Call(child, down, vkReturn, lp|repeat)
				if a.terminalEnter.held != key {
					return errors.New("resumed Win32 repeat was not claimed")
				}
			}
			// Without the intervening repeat or blur, MyGo filters this
			// physical key-up itself. All four paths must be silent.
			send.Call(child, up, vkReturn, lp|released)
			copyBytes, err := delta()
			if err != nil {
				return err
			}
			next, err := tap()
			if err != nil {
				return err
			}
			fmt.Printf("Win32 keypad=%t blur=%t repeat=%t gesture=%d next=%d control=%d\n", key == keypadEnter, tc.blur, tc.resume, len(copyBytes), len(next), len(control))
			if copyBytes != "" || next != control {
				return errors.New("Win32 menu changed terminal input")
			}
		}
	}
	return nil
}
