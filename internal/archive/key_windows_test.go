package archive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestReadKeyWindowsMetadata(t *testing.T) {
	info := windows.ByHandleFileInformation{NumberOfLinks: 1}
	if !unlinkedKey(info) {
		t.Fatal("single file rejected")
	}
	info.NumberOfLinks = 2
	if unlinkedKey(info) {
		t.Fatal("hard link accepted")
	}
	info.NumberOfLinks = 1
	info.FileAttributes = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_ARCHIVE
	if unlinkedKey(info) {
		t.Fatal("reparse point accepted")
	}
}

// Set a junction on an empty temporary directory. Using the native API
// preserves permission errors independently of the Windows UI language.
func makeJunction(link, target string) error {
	if err := os.Mkdir(link, 0700); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	substitute, err := windows.UTF16FromString("\\??\\" + target)
	if err != nil {
		return err
	}
	// Mount point with an empty print name and two NUL terminators.
	size := uint16(len(substitute) * 2)
	buf := binary.LittleEndian.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	for _, v := range []uint16{8 + size + 2, 0, 0, size - 2, size, 0} {
		buf = binary.LittleEndian.AppendUint16(buf, v)
	}
	for _, v := range append(substitute, 0) {
		buf = binary.LittleEndian.AppendUint16(buf, v)
	}
	var returned uint32
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT,
		&buf[0], uint32(len(buf)), nil, 0, &returned, nil)
}

func TestReadKeyJunctionParent(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "target"), 0700); err != nil {
		t.Fatal(err)
	}
	raw := testKey(t, false)
	if err := os.WriteFile(filepath.Join(dir, "target", "key"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := makeJunction(filepath.Join(dir, "junction"), filepath.Join(dir, "target")); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skipf("cannot create temporary junction: %v", err)
		}
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "junction", "key")
	if data, err := os.ReadFile(alias); err != nil || !bytes.Equal(data, raw) {
		t.Fatal("junction did not resolve to the test key")
	}
	rejectKey(t, alias)
}
