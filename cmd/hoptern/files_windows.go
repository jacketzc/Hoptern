package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

var (
	errPinnedDirectory = windows.ERROR_SHARING_VIOLATION
	errStaleEntry      = errors.New("file changed, refresh the directory")
	errNotDirectory    = errors.New("not a directory")
	errLink            = errors.New("unsafe link")
)

// Read metadata and identity from the same handle. os.Lstat may defer
// opening the name until os.SameFile, when it can refer to a replacement
// or conflict with a concurrent reader. Inspect the link itself.
func localEntryInfo(name string) (os.FileInfo, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	const flags = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, &os.PathError{Op: "lstat", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(h), name)
	defer f.Close()
	return f.Stat()
}

func openLocalEntry(name string, directory bool) (*os.File, error) {
	options := uint32(windows.FILE_NON_DIRECTORY_FILE)
	if directory {
		options = windows.FILE_DIRECTORY_FILE
	}
	return winfile.Open(name, windows.FILE_GENERIC_READ, windows.FILE_OPEN, options)
}

func chmodLocalEntry(name string, mode os.FileMode) error {
	f, err := winfile.Open(name, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES, windows.FILE_OPEN, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Chmod(mode)
}

func renameLocalEntry(dir *os.File, name, dest string) error {
	if dir != nil {
		name = filepath.Join(dir.Name(), name)
	}
	f, err := winfile.Open(name, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return winfile.Rename(f, dest, false)
}

func removeLocalDirectory(name string) error {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	return windows.RemoveDirectory(p)
}
