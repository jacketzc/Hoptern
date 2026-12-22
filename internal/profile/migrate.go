package profile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/jacketzc/Hoptern/internal/storage"
)

// PrepareData runs under the profile lock. Protect the data directory too,
// since two different configuration roots may point at the same data home.
func PrepareData(config, data string) (*os.File, error) {
	if err := os.MkdirAll(data, 0700); err != nil {
		return nil, err
	}
	dst, err := os.Lstat(data)
	if err != nil {
		return nil, err
	}
	if !dst.IsDir() {
		return nil, Invalid
	}
	src, err := os.Stat(config)
	if err != nil {
		return nil, err
	}
	if os.SameFile(src, dst) {
		return nil, nil
	}
	lock, err := lockProfile(filepath.Join(data, "lock"))
	if err != nil {
		return nil, err
	}
	if err = migrateFiles(config, data); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func migrateFiles(config, data string) error {
	copyOne := func(from, to string) error {
		info, err := os.Lstat(from)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return Invalid
		}
		b, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		return storage.Write(to, b)
	}
	entries, err := os.ReadDir(config)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "places-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		dest := filepath.Join(data, name)
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			if err = copyOne(filepath.Join(config, name), dest); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	// Publish the pair in one directory rename, even across XDG volumes.
	// The new directory is authoritative, including after the queue empties.
	dest := filepath.Join(data, "transfers")
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	old := filepath.Join(config, "transfers")
	st, err := os.Lstat(old)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return Invalid
	}
	stage, err := os.MkdirTemp(data, ".transfers-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for _, name := range []string{"tasks.json", "tasks.json.bak"} {
		from := filepath.Join(old, name)
		if _, err = os.Lstat(from); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err = copyOne(from, filepath.Join(stage, name)); err != nil {
			return err
		}
	}
	return os.Rename(stage, dest)
}
