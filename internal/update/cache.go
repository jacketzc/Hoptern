package update

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jacketzc/Hoptern/internal/storage"
)

// A receipt is written from the open handles before any payload is written.
// Store it with local application data, outside the directory users open to
// collect packages. The application data lock and Client.download serialize IO.
type cacheReceipt struct {
	Version, Folder, DirectoryID, FileID string
	Pending                              bool
}

type cacheIndex map[string]cacheReceipt

func (e cacheReceipt) valid(name string) bool {
	if _, ok := parseVersion(e.Version); !ok || strings.HasPrefix(e.Version, "v") || strings.Contains(e.Version, "-") ||
		e.DirectoryID == "" || e.FileID == "" || name == "" {
		return false
	}
	if e.Folder != e.Version {
		suffix, ok := strings.CutPrefix(e.Folder, e.Version+"-")
		if !ok || len(suffix) < 26 || strings.Trim(suffix, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
			return false
		}
	}
	r := Release{tag: e.Version}
	return name == r.Name(Installed) || name == r.Name(Portable)
}

func (c *Client) indexPath() string {
	return filepath.Join(filepath.Dir(c.file), "update-cache.json")
}

func (c *Client) loadIndex() (cacheIndex, error) {
	index := make(cacheIndex)
	b, err := os.ReadFile(c.indexPath())
	if errors.Is(err, os.ErrNotExist) {
		return index, nil
	}
	if err != nil || json.Unmarshal(b, &index) != nil || index == nil {
		return nil, ErrCache
	}
	for name, e := range index {
		if !e.valid(name) {
			return nil, ErrCache
		}
	}
	return index, nil
}

func (c *Client) saveIndex(index cacheIndex) error {
	b, err := json.Marshal(index)
	if err != nil || storage.WriteDurable(c.indexPath(), b) != nil {
		return ErrCache
	}
	return nil
}

// Always reserve a fresh directory before a new download. A previous attempt
// might have lost its name to another file, even in a directory we created.
func (c *Client) reserve(version string) (cacheReceipt, *os.File, error) {
	if err := os.Mkdir(c.cache, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return cacheReceipt{}, nil, ErrCache
	}
	if info, err := os.Lstat(c.cache); err != nil || !info.IsDir() {
		return cacheReceipt{}, nil, ErrCache
	}
	root, err := os.OpenRoot(c.cache)
	if err != nil {
		return cacheReceipt{}, nil, ErrCache
	}
	defer root.Close()
	e := cacheReceipt{Version: version, Folder: version}
	err = root.Mkdir(e.Folder, 0700)
	if errors.Is(err, os.ErrExist) {
		e.Folder = version + "-" + rand.Text()
		err = root.Mkdir(e.Folder, 0700)
	}
	if err != nil {
		return cacheReceipt{}, nil, ErrCache
	}
	parent, err := openCacheObject(filepath.Join(c.cache, e.Folder), true, false)
	if err != nil {
		return cacheReceipt{}, nil, ErrCache
	}
	e.DirectoryID = cacheIdentity(parent)
	if e.DirectoryID == "" {
		parent.Close()
		return cacheReceipt{}, nil, ErrCache
	}
	return e, parent, nil
}

// A missing or substituted object is no longer ours. A busy or inaccessible
// object is left for a later cleanup. Never delete through a reparse point.
func removeOwned(path, id string, directory bool) bool {
	f, err := openCacheObject(path, directory, true)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	defer f.Close()
	actual := cacheIdentity(f)
	if actual == "" {
		return false
	}
	return actual != id || unlinkCacheObject(f, directory) == nil
}

// A transient sharing or I/O error must not retire a receipt. Only a
// confirmed absence or a different identity allows a new reservation.
func probeCacheObject(path, id string, directory bool) (bool, error) {
	f, err := openCacheObject(path, directory, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, ErrCache
	}
	defer f.Close()
	actual := cacheIdentity(f)
	if actual == "" {
		return false, ErrCache
	}
	return actual == id, nil
}

func matchesCacheObject(path, id string, directory bool) bool {
	match, _ := probeCacheObject(path, id, directory)
	return match
}

// A pending receipt must survive a sharing violation on its partial.
func (e cacheReceipt) clearPartial(path string) bool {
	return !e.Pending || runtime.GOOS != "windows" || removeOwned(path+".part", e.FileID, false)
}

// Cleanup only visits recorded objects. An anonymous Linux download never
// grants ownership of a corresponding .part name.
func (c *Client) Cleanup() {
	c.download.Lock()
	defer c.download.Unlock()
	local, ok := parseVersion(c.current)
	if !ok {
		return
	}
	index, err := c.loadIndex()
	if err != nil {
		return
	}
	changed := false
	for name, e := range index {
		version, _ := parseVersion(e.Version)
		if version > local && !e.Pending {
			continue
		}
		dir := filepath.Join(c.cache, e.Folder)
		path := filepath.Join(dir, name)
		owned, err := probeCacheObject(dir, e.DirectoryID, true)
		if err != nil {
			continue
		}
		if owned {
			if !e.clearPartial(path) {
				continue
			}
			if version > local {
				published, err := probeCacheObject(path, e.FileID, false)
				if err != nil {
					continue
				}
				if published {
					// Publication completed just before an interruption.
					e.Pending = false
					index[name] = e
					changed = true
					continue
				}
			}
			if version <= local && !removeOwned(path, e.FileID, false) {
				continue
			}
			removeOwned(dir, e.DirectoryID, true)
		}
		delete(index, name)
		changed = true
	}
	if changed {
		_ = c.saveIndex(index)
	}
}
