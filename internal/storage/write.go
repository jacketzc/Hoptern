// Package storage publishes private application state in the destination directory.
package storage

import (
	"os"
	"path/filepath"
)

func Write(name string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".hoptern-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return replace(f.Name(), name)
}
