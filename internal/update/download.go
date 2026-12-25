package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	receipt      cacheReceipt
}

func (v verifiedFile) verifyDisk(ctx context.Context) error {
	if !matchesCacheObject(filepath.Dir(v.path), v.receipt.DirectoryID, true) {
		return ErrCache
	}
	f, err := openCacheObject(v.path, false, false)
	if err != nil {
		return ErrCache
	}
	defer f.Close()
	if cacheIdentity(f) != v.receipt.FileID {
		return ErrCache
	}
	if err := verify(ctx, f, io.Discard, v.size, v.digest, nil); err != nil {
		return err
	}
	if !matchesCacheObject(v.path, v.receipt.FileID, false) {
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
	return c.lastFile.verifyDisk(ctx)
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
	index, err := c.loadIndex()
	if err != nil {
		return "", err
	}
	file := verifiedFile{digest: digest, size: a.Size}
	if e, ok := index[a.Name]; ok {
		dir := filepath.Join(c.cache, e.Folder)
		file.path, file.receipt = filepath.Join(dir, a.Name), e
		owned, err := probeCacheObject(dir, e.DirectoryID, true)
		if owned {
			if !e.clearPartial(file.path) {
				return "", ErrCache
			}
			owned, err = probeCacheObject(file.path, e.FileID, false)
		}
		if err != nil {
			return "", err
		}
		if owned {
			err = file.verifyDisk(ctx)
			if err == nil {
				c.lastFile = file
				return file.path, nil
			}
			if err == ErrLength || err == ErrChecksum {
				// A fresh identity check on the deletion handle protects
				// a replacement that arrived during the digest read.
				if removeOwned(file.path, e.FileID, false) {
					removeOwned(dir, e.DirectoryID, true)
				}
			}
			return "", err
		}
	}

	resp, err := c.get(ctx, a.URL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != a.Size {
		return "", ErrLength
	}
	e, parent, err := c.reserve(r.Version())
	if err != nil {
		return "", ErrCache
	}
	dir := filepath.Join(c.cache, e.Folder)
	file.path = filepath.Join(dir, a.Name)
	record := func(f *os.File) error {
		e.FileID = cacheIdentity(f)
		if e.FileID == "" {
			return ErrCache
		}
		e.Pending = true
		index[a.Name] = e
		return c.saveIndex(index)
	}
	err = file.receive(ctx, parent, resp.Body, progress, record)
	parent.Close()
	if err != nil {
		removeOwned(dir, e.DirectoryID, true)
		return "", err
	}
	// If the final record cannot be saved, the durable pending record
	// still binds the published object to this same file identity.
	e.Pending = false
	index[a.Name] = e
	_ = c.saveIndex(index)
	file.receipt = e
	c.lastFile = file
	return file.path, nil
}

// Keep both handles open through the disk readback and the atomic no-replace
// operation. Neither publication nor cancellation reopens a partial by name.
func (v verifiedFile) receive(ctx context.Context, parent *os.File, body io.Reader, progress func(int64, int64), record func(*os.File) error) (err error) {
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
	if err := record(f); err != nil {
		return err
	}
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
