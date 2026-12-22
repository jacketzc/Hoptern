package storage

import (
	"os"
	"path/filepath"
)

func WriteDurable(name string, data []byte) error {
	if err := Write(name, data); err != nil {
		return err
	}
	dir := filepath.Dir(name)
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func replace(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	// The rename is committed. Callers that retire credentials must never
	// roll back a reference that is already visible.
	return nil
}

func Directories() (config, data, cache string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	xdg := func(key, fallback string) string {
		base := os.Getenv(key)
		if !filepath.IsAbs(base) {
			base = filepath.Join(home, fallback)
		}
		return filepath.Join(base, "hoptern")
	}
	return xdg("XDG_CONFIG_HOME", ".config"), xdg("XDG_DATA_HOME", ".local/share"), xdg("XDG_CACHE_HOME", ".cache"), nil
}
