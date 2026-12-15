package main

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Session-only generic test item. Never enumerate the store. Only read the
// unpredictable test name after our write succeeds.
func TestSessionItem(t *testing.T) {
	type item struct {
		Flags, Kind     uint32
		Target, Comment *uint16
		Written         syscall.Filetime
		Size            uint32
		Blob            *byte
		Persist, Count  uint32
		Attributes      uintptr
		Alias, User     *uint16
	}
	dll := syscall.NewLazyDLL("advapi32.dll")
	name, _ := syscall.UTF16PtrFromString(fmt.Sprintf("Hoptern-T0-%x", randBytes()))
	user, _ := syscall.UTF16PtrFromString("fixture")
	value := randBytes()
	in := item{Kind: 1, Target: name, User: user, Size: uint32(len(value)), Blob: &value[0], Persist: 1}
	ok, _, e := dll.NewProc("CredWriteW").Call(uintptr(unsafe.Pointer(&in)), 0)
	if ok == 0 {
		t.Fatal(e)
	}
	read, free := dll.NewProc("CredReadW"), dll.NewProc("CredFree")
	var out *item
	defer func() {
		ok, _, e := dll.NewProc("CredDeleteW").Call(uintptr(unsafe.Pointer(name)), 1, 0)
		if ok == 0 {
			t.Fatal("delete fixture", e)
		}
		ok, _, e = read.Call(uintptr(unsafe.Pointer(name)), 1, 0, uintptr(unsafe.Pointer(&out)))
		if ok != 0 {
			free.Call(uintptr(unsafe.Pointer(out)))
			t.Fatal("fixture remained")
		}
		if e != syscall.Errno(1168) {
			t.Fatal(e)
		}
		t.Log("deleted; absence confirmed")
	}()
	ok, _, e = read.Call(uintptr(unsafe.Pointer(name)), 1, 0, uintptr(unsafe.Pointer(&out)))
	if ok == 0 {
		t.Fatal(e)
	}
	defer free.Call(uintptr(unsafe.Pointer(out)))
	if out.Size != in.Size || !bytes.Equal(value, unsafe.Slice(out.Blob, out.Size)) {
		t.Fatal("mismatch")
	}
	t.Log("session-only random item round trip")
}
func randBytes() []byte { b := make([]byte, 32); rand.Read(b); return b }

func TestEnumeration(t *testing.T) {
	dir := t.TempDir()
	const count = 2048
	for i := range count {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("数据 %04d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	items, err := os.ReadDir(dir)
	if err != nil || len(items) != count {
		t.Fatalf("got %d, err %v", len(items), err)
	}
	t.Logf("os.ReadDir local empty files=%d sorted duration=%v", len(items), time.Since(start))
}
