package storage

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func replace(from, to string) error {
	src, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(src, dst, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func Directories() (config, data, cache string, err error) {
	roaming, local := os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(roaming) || !filepath.IsAbs(local) {
		return "", "", "", os.ErrInvalid
	}
	data = filepath.Join(local, "Hoptern")
	return filepath.Join(roaming, "Hoptern"), data, filepath.Join(data, "Cache"), nil
}

// MoveFileEx above already includes MOVEFILE_WRITE_THROUGH. Windows
// directory handles do not support the POSIX directory fsync sequence.
func WriteDurable(name string, data []byte) error { return Write(name, data) }
