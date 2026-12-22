package main

import (
	"context"
	"hash/fnv"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	findWindowEx = windows.NewLazySystemDLL("user32.dll").NewProc("FindWindowExW")
	notifyIcon   = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
)

func trayHost(ctx context.Context, requireItem bool) bool {
	shell, _ := windows.UTF16PtrFromString("Shell_TrayWnd")
	if hwnd, _, _ := findWindowEx.Call(0, 0, uintptr(unsafe.Pointer(shell)), 0); hwnd == 0 {
		return false
	}
	if !requireItem {
		return true
	}
	// An overflow icon can have empty Bounds. Probe Explorer with a no-op
	// NIM_MODIFY of our own icon instead. The hidden window class and ID
	// derivation match MyGo beta.13's tray backend. Fail closed on changes.
	class, _ := windows.UTF16PtrFromString("MyGoApp")
	var hwnd uintptr
	for ctx.Err() == nil {
		hwnd, _, _ = findWindowEx.Call(0, hwnd, uintptr(unsafe.Pointer(class)), 0)
		if hwnd == 0 {
			return false
		}
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid); err != nil || pid != uint32(os.Getpid()) {
			continue
		}
		h := fnv.New32a()
		h.Write([]byte(trayID))
		// NOTIFYICONDATAW_V1_SIZE, through szTip[64].
		data := struct {
			Size      uint32
			Window    uintptr
			ID, Flags uint32
			Callback  uint32
			Icon      uintptr
			Tip       [64]uint16
		}{Window: hwnd, ID: h.Sum32() | 1<<31}
		data.Size = uint32(unsafe.Sizeof(data))
		ok, _, _ := notifyIcon.Call(1, uintptr(unsafe.Pointer(&data)))
		return ok != 0
	}
	return false
}
