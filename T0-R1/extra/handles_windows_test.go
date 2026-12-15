package main

import (
	"log"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestHandleTrend(t *testing.T) {
	h := startHost()
	defer h.stop()
	handles := syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessHandleCount")
	for i := 0; i <= 100; i++ {
		if i != 0 {
			u := h.open()
			waitFor(u, "PTY-80x24")
			u.Close()
			select {
			case <-u.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("close timeout")
			}
		}
		if i%20 == 0 {
			runtime.GC()
			time.Sleep(100 * time.Millisecond)
			var n uint32
			ok, _, e := handles.Call(^uintptr(0), uintptr(unsafe.Pointer(&n)))
			if ok == 0 {
				t.Fatal(e)
			}
			log.Printf("cycles=%d handles=%d goroutines=%d", i, n, runtime.NumGoroutine())
		}
	}
}
