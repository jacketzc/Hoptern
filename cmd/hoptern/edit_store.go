package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/storage"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
)

// A copy belongs to one profile, effective route, host key pair and POSIX
// name. No endpoint credentials or automatic-upload grants go to disk.
type editIdentity struct {
	Route, HostKey, JumpKey, Remote string
}

func editHash(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func editKey(target remote.Target, l transfer.Lease, name string) editIdentity {
	return editIdentity{editHash(target), l.HostKey, l.JumpKey, name}
}

type editRecord struct {
	editIdentity
	Original, Uploaded string
	Modified           int64
	Mode               os.FileMode
	WorkID             int64 `json:",omitempty"`
}

func (r editRecord) save(dir string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return storage.WriteDurable(filepath.Join(dir, "copy.json"), b)
}

func (r editRecord) filename(dir string) string {
	// Never pass a remote basename (including launchers and shortcuts) to
	// the OS. Only keep known text extensions for syntax highlighting.
	ext := strings.ToLower(path.Ext(r.Remote))
	switch ext {
	case ".txt", ".md", ".json", ".log", ".yaml", ".yml", ".toml", ".ini":
	default:
		ext = ".txt"
	}
	base := "working"
	if r.WorkID != 0 {
		base += "-" + strconv.FormatInt(r.WorkID, 10)
	}
	return filepath.Join(dir, base+ext)
}

func (a *app) initEdits() error {
	root := filepath.Join(a.storageDir(), "edits")
	if err := privateEditDir(root); err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	a.edits = &editManager{root: root, copies: make(map[editIdentity]*editCopy)}
	for _, entry := range entries {
		if !entry.IsDir() || len(entry.Name()) != 64 {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if err := privateEditDir(dir); err != nil {
			continue
		}
		f, err := openLocalEntry(filepath.Join(dir, "copy.json"), false)
		if err != nil {
			// Never launch an incomplete or unreadable copy.
			continue
		}
		var r editRecord
		err = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&r)
		f.Close()
		if err != nil || editHash(r.editIdentity) != entry.Name() || !path.IsAbs(r.Remote) || path.Clean(r.Remote) != r.Remote ||
			r.HostKey == "" || len(r.Uploaded) != 64 || len(r.Original) != 64 {
			continue
		}
		// Recovery reads the working file only. Never reconnect or post a
		// save prompt until the user explicitly resumes this copy.
		a.edits.copies[r.editIdentity] = &editCopy{record: r, dir: dir}
	}
	return nil
}

// Recheck the opened handle and the name on both ends of the read. Reading
// at most the opened size also bounds a racing append or a malformed server stream.
func readEdit(ctx context.Context, c *sftp.Client, name string, out io.Writer) (string, error) {
	var f interface {
		io.ReadCloser
		Stat() (os.FileInfo, error)
	}
	var err error
	if c == nil {
		f, err = openLocalEntry(name, false)
	} else {
		if err = checkFileDir(c, path.Dir(name)); err != nil {
			return "", err
		}
		info, e := c.Lstat(name)
		if e != nil {
			return "", e
		}
		if !info.Mode().IsRegular() {
			return "", errStaleEntry
		}
		f, err = c.Open(name)
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Size() < 0 {
		return "", errStaleEntry
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, out), fileCopyReader{ctx, io.LimitReader(f, st.Size())})
	if err != nil {
		return "", err
	}
	e := fileEntry{st, name}
	after, err := f.Stat()
	if err != nil {
		return "", err
	}
	if n != st.Size() || !sameFileEntry(e, after, c != nil) {
		return "", errStaleEntry
	}
	if err := checkFileEntry(c, e); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), ctx.Err()
}

// Publish metadata before invoking an editor. A failed download can never
// replace a previously opened working file, including after a crash.
func downloadEdit(ctx context.Context, c *sftp.Client, dir string, key editIdentity, e fileEntry) (editRecord, error) {
	return fetchEdit(ctx, c, dir, key, e, nil)
}

var errEditDirty = errors.New("有未上传的修改，请先另存 / Save pending edits before reloading")

func (r editRecord) checkClean(ctx context.Context, dir string) error {
	sum, err := readEdit(ctx, nil, r.filename(dir), io.Discard)
	if err == nil && sum != r.Uploaded {
		return errEditDirty
	}
	return err
}

func reloadEdit(ctx context.Context, c *sftp.Client, dir string, previous editRecord) (editRecord, error) {
	if err := previous.checkClean(ctx, dir); err != nil {
		return previous, err
	}
	if err := checkFileDir(c, path.Dir(previous.Remote)); err != nil {
		return previous, err
	}
	info, err := c.Lstat(previous.Remote)
	if err != nil {
		return previous, err
	}
	return fetchEdit(ctx, c, dir, previous.editIdentity, fileEntry{info, previous.Remote}, &previous)
}

func fetchEdit(ctx context.Context, c *sftp.Client, dir string, key editIdentity, e fileEntry, previous *editRecord) (editRecord, error) {
	r := editRecord{editIdentity: key, Modified: e.ModTime().UnixNano(), Mode: e.Mode()}
	if c == nil || key.HostKey == "" || e.path != key.Remote || !e.Mode().IsRegular() {
		return r, os.ErrInvalid
	}
	if !textCandidate(e.Name(), e.Mode()) {
		return r, errNotText
	}
	if err := checkFileDir(c, path.Dir(e.path)); err != nil {
		return r, err
	}
	if err := checkFileEntry(c, e); err != nil {
		return r, err
	}
	if err := privateEditDir(dir); err != nil {
		return r, err
	}
	f, err := os.CreateTemp(dir, "download-*")
	if err != nil {
		return r, err
	}
	defer os.Remove(f.Name())
	r.Original, err = readEdit(ctx, c, key.Remote, f)
	if err == nil {
		if _, err = f.Seek(0, io.SeekStart); err == nil {
			err = checkTextContent(ctx, f)
		}
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = checkFileEntry(c, e)
	}
	if err != nil {
		return r, err
	}
	if previous != nil {
		// A save can race the download even when metadata is unchanged.
		if err = previous.checkClean(ctx, dir); err != nil {
			return r, err
		}
		if r.Original == previous.Original && r.Modified == previous.Modified && r.Mode == previous.Mode {
			return *previous, nil
		}
		// Keep the old path intact even if an editor saves after the last
		// check. Only switch the durable pointer once the new file is ready.
		r.WorkID = time.Now().UnixNano()
	}
	if err = ctx.Err(); err != nil {
		return r, err
	}
	if err = renameLocalEntry(nil, f.Name(), r.filename(dir)); err != nil {
		return r, err
	}
	r.Uploaded = r.Original
	return r, r.save(dir)
}

// Freeze the approved bytes. External editors can save by renaming, or
// overwrite the same inode again while an upload is still in the queue.
func freezeEdit(ctx context.Context, dir string, r editRecord, expected string) (string, error) {
	f, err := os.CreateTemp(dir, "send-*")
	if err != nil {
		return "", err
	}
	digest, err := readEdit(ctx, nil, r.filename(dir), f)
	if err == nil && digest != expected {
		err = errStaleEntry
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
