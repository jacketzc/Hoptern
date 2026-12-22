// Package managedkeys confines restored key material to private, locally
// named files. A profile path alone never grants permission to remove a file.
package managedkeys

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Record struct {
	Name, Identity, Digest string
	Size                   int64
}

func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (r Record) Valid() bool {
	_, err := hex.DecodeString(r.Name + r.Digest)
	return err == nil && len(r.Name) == 32 && len(r.Digest) == 64 && r.Identity != "" && r.Size > 0
}

func (r Record) Path(root string) string {
	return filepath.Join(root, "keys", r.Name)
}

// Alias checks for an alternate local name before cleanup. Never resolve a
// foreign or UNC profile path to decide whether to retire a local key.
func (r Record) Alias(root, path string) bool {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.VolumeName(path), filepath.VolumeName(root)) || strings.HasPrefix(path, `\\`) {
		return false
	}
	a, err := os.Lstat(r.Path(root))
	if err != nil {
		return false
	}
	b, err := os.Stat(path)
	return err == nil && os.SameFile(a, b)
}

// Create journals ownership of the empty file before writing any private
// bytes. The caller can recover a short write even after process termination.
func Create(root string, data []byte, journal func(Record) error) (Record, error) {
	var random [16]byte
	rand.Read(random[:])
	r := Record{Name: hex.EncodeToString(random[:]), Digest: Digest(data), Size: int64(len(data))}
	if !filepath.IsAbs(root) || len(data) == 0 {
		return Record{}, os.ErrInvalid
	}
	if err := ensureDirectory(root); err != nil {
		return Record{}, err
	}
	f, err := openKey(r.Path(root), true, false)
	if err != nil {
		return Record{}, err
	}
	r.Identity, err = identity(f)
	if err == nil {
		err = journal(r)
	}
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = SyncDir(filepath.Dir(r.Path(root)))
	}
	return r, err
}

// Check the recorded file before reuse, or remove just this object. Only
// uncommitted creations may have stopped partway through writing the key.
func (r Record) Check(root string, remove, staged bool) error {
	if !r.Valid() || !filepath.IsAbs(root) {
		return os.ErrInvalid
	}
	f, err := openKey(r.Path(root), false, remove)
	if err != nil {
		if remove && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	id, err := identity(f)
	if err != nil {
		return err
	}
	if id != r.Identity {
		return os.ErrInvalid
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, r.Size+1))
	if err != nil {
		return err
	}
	if !(staged && remove && n < r.Size) && (n != r.Size || hex.EncodeToString(h.Sum(nil)) != r.Digest) {
		return os.ErrInvalid
	}
	if remove {
		return unlink(f)
	}
	return nil
}
