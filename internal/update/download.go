package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func validSHA(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (c *Client) expected(ctx context.Context, r *Release, a asset) (string, error) {
	var digest string
	if a.Digest != "" {
		value, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok || !validSHA(value) {
			return "", ErrChecksum
		}
		digest = strings.ToLower(value)
	}
	for _, x := range r.assets {
		if x.Name != sums {
			continue
		}
		manifest, err := r.asset(sums)
		if err != nil {
			return "", err
		}
		if manifest.Size > 128<<10 {
			return "", ErrLength
		}
		b, err := c.read(ctx, manifest.URL, manifest.Size)
		if err != nil {
			return "", err
		}
		if int64(len(b)) != manifest.Size {
			return "", ErrLength
		}
		if manifest.Digest != "" && manifest.Digest != "sha256:"+hashText(b) {
			return "", ErrChecksum
		}
		found := false
		for line := range strings.SplitSeq(string(b), "\n") {
			line = strings.TrimSuffix(line, "\r")
			if len(line) < 66 || line[66:] != a.Name || (line[64:66] != "  " && line[64:66] != " *") {
				continue
			}
			hash := strings.ToLower(line[:64])
			if found || !validSHA(hash) || digest != "" && hash != digest {
				return "", ErrChecksum
			}
			found, digest = true, hash
		}
		if !found {
			return "", ErrChecksum
		}
		break
	}
	if digest == "" {
		return "", ErrChecksum
	}
	return digest, nil
}

func hashText(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Only this folder and the exact package names it owns are eligible for cleanup.
const owner = ".hoptern-update"

func (c *Client) root(create bool) (*os.Root, error) {
	if create {
		if err := os.Mkdir(c.cache, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, ErrCache
		}
	}
	if info, err := os.Lstat(c.cache); err != nil || !info.IsDir() {
		return nil, ErrCache
	}
	return os.OpenRoot(c.cache)
}

func versionDir(root *os.Root, v string, create bool) (*os.Root, error) {
	made := false
	if create {
		err := root.Mkdir(v, 0700)
		made = err == nil
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, ErrCache
		}
	}
	if info, err := root.Lstat(v); err != nil || !info.IsDir() {
		return nil, ErrCache
	}
	dir, err := root.OpenRoot(v)
	if err != nil {
		return nil, ErrCache
	}
	if made {
		err = dir.WriteFile(owner, []byte(v), 0600)
	}
	info, statErr := dir.Lstat(owner)
	if err == nil && statErr == nil && info.Mode().IsRegular() && info.Size() == int64(len(v)) {
		if b, err := dir.ReadFile(owner); err == nil && string(b) == v {
			return dir, nil
		}
	}
	dir.Close()
	return nil, ErrCache
}

// Cleanup removes only managed remnants and packages superseded by the running build.
func (c *Client) Cleanup() {
	c.download.Lock()
	defer c.download.Unlock()
	local, ok := parseVersion(c.current)
	if !ok {
		return
	}
	root, err := c.root(false)
	if err != nil {
		return
	}
	defer root.Close()
	top, err := root.Open(".")
	if err != nil {
		return
	}
	defer top.Close()
	entries, _ := top.ReadDir(-1)
	for _, entry := range entries {
		v := entry.Name()
		value, ok := parseVersion(v)
		if !entry.IsDir() || !ok || strings.HasPrefix(v, "v") || strings.Contains(v, "-") {
			continue
		}
		dir, err := versionDir(root, v, false)
		if err != nil {
			continue
		}
		r := Release{tag: v}
		for _, k := range []Kind{Installed, Portable} {
			name := r.Name(k)
			removeRegular(dir, name+".part")
			if value <= local {
				removeRegular(dir, name)
			}
		}
		if value <= local {
			removeRegular(dir, owner)
		}
		dir.Close()
		if value <= local {
			_ = root.Remove(v)
		}
	}
}

func removeRegular(dir *os.Root, name string) {
	if info, err := dir.Lstat(name); err == nil && info.Mode().IsRegular() {
		_ = dir.Remove(name)
	}
}

func verify(ctx context.Context, src io.Reader, dst io.Writer, size int64, digest string, progress func(int64, int64)) error {
	h := sha256.New()
	buf := make([]byte, 64<<10)
	var n int64
	for {
		if ctx.Err() != nil {
			return requestError(ctx, ctx.Err())
		}
		count, err := src.Read(buf)
		n += int64(count)
		if n > size {
			return ErrLength
		}
		if count > 0 {
			if _, writeErr := dst.Write(buf[:count]); writeErr != nil {
				return ErrCache
			}
			h.Write(buf[:count])
			if progress != nil && n < size {
				progress(n, size)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return requestError(ctx, err)
		}
	}
	if ctx.Err() != nil {
		return requestError(ctx, ctx.Err())
	}
	if n != size {
		return ErrLength
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return ErrChecksum
	}
	return nil
}

type verifiedFile struct {
	path, digest string
	size         int64
}

func (v verifiedFile) verifyDisk(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ErrCache
	}
	f, err := os.Open(path)
	if err != nil {
		return ErrCache
	}
	defer f.Close()
	if err := verify(ctx, f, io.Discard, v.size, v.digest, nil); err != nil {
		return err
	}
	opened, err := f.Stat()
	current, statErr := os.Lstat(path)
	if err != nil || statErr != nil || !os.SameFile(opened, info) || !os.SameFile(opened, current) {
		return ErrCache
	}
	return nil
}

// Reverify checks the last delivered file again before revealing it, without
// any network request or trust in metadata stored next to the download.
func (c *Client) Reverify(ctx context.Context, path string) error {
	c.download.Lock()
	defer c.download.Unlock()
	if path == "" || c.lastFile.path != path {
		return ErrCache
	}
	return c.lastFile.verifyDisk(ctx, path)
}

// Download verifies both cached and fresh bytes. Only a verified file receives
// an installable name. The caller decides when to show its containing folder.
func (c *Client) Download(ctx context.Context, r *Release, k Kind, progress func(int64, int64)) (string, error) {
	c.download.Lock()
	defer c.download.Unlock()
	local, ok := parseVersion(c.current)
	if r == nil || !ok {
		return "", ErrRelease
	}
	if remote, ok := parseVersion(r.tag); !ok || remote <= local || strings.Contains(r.tag, "-") {
		return "", ErrRelease
	}
	a, err := r.asset(r.Name(k))
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	digest, err := c.expected(ctx, r, a)
	if err != nil {
		return "", err
	}
	root, err := c.root(true)
	if err != nil {
		return "", ErrCache
	}
	defer root.Close()
	dir, err := versionDir(root, r.Version(), true)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	target := filepath.Join(c.cache, r.Version(), a.Name)
	file := verifiedFile{target, digest, a.Size}
	if info, err := dir.Lstat(a.Name); err == nil {
		if !info.Mode().IsRegular() {
			return "", ErrCache
		}
		err = file.verifyDisk(ctx, target)
		if err == nil {
			c.lastFile = file
			return target, nil
		}
		if err == ErrLength || err == ErrChecksum {
			removeRegular(dir, a.Name)
		}
		return "", err
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", ErrCache
	}

	resp, err := c.get(ctx, a.URL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != a.Size {
		return "", ErrLength
	}
	parent, err := dir.Open(".")
	if err != nil {
		return "", ErrCache
	}
	defer parent.Close()
	if err := file.receive(ctx, parent, resp.Body, progress); err != nil {
		return "", err
	}
	c.lastFile = file
	return target, nil
}

// Keep both handles open through the disk readback and the atomic no-replace
// operation. Neither publication nor cancellation reopens a partial by name.
func (v verifiedFile) receive(ctx context.Context, parent *os.File, body io.Reader, progress func(int64, int64)) (err error) {
	name := filepath.Base(v.path)
	f, err := stagePackage(parent, name)
	if err != nil {
		return ErrCache
	}
	published := false
	defer func() {
		if !published && discardPackage(f) != nil {
			err = ErrCache
		}
		if f.Close() != nil {
			err = ErrCache
		}
	}()
	if err := verify(ctx, body, f, v.size, v.digest, progress); err != nil {
		return err
	}
	if f.Sync() != nil {
		return ErrCache
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ErrCache
	}
	if err := verify(ctx, f, io.Discard, v.size, v.digest, nil); err != nil {
		return err
	}
	// Report the last bytes only after the on-disk digest has passed.
	if progress != nil {
		progress(v.size, v.size)
	}
	opened, err := parent.Stat()
	current, statErr := os.Lstat(filepath.Dir(v.path))
	if err != nil || statErr != nil || !os.SameFile(opened, current) {
		return ErrCache
	}
	if ctx.Err() != nil {
		return requestError(ctx, ctx.Err())
	}
	if publishPackage(f, parent, name) != nil {
		return ErrCache
	}
	published = true
	return nil
}
