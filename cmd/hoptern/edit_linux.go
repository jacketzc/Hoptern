package main

import (
	"errors"
	"os"
)

func privateEditDir(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	f, err := openLocalEntry(dir, true)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Chmod(0700)
}
