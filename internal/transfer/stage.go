package transfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/pkg/sftp"
)

var errLinkUnconfirmed = errors.New("另存结果未知，请检查远程文件后取消任务 / Save As result unknown, check remote files and cancel this task")
var errStage = errors.New("cannot prove ownership of staging file, choose a new name to restart")

func remotePartial(dest, id string) string {
	return path.Join(path.Dir(dest), ".hoptern-"+id+".stage", "payload")
}

// Mkdir is exclusive. The SFTP client does not support a mode argument,
// so do not create any files until the private mode has been confirmed.
func (fs filesystem) privateDir(dir string) error {
	st, err := fs.stat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm() != 0700 {
		return errStage
	}
	return nil
}

func (fs filesystem) newRemotePartial(r *record) (file, error) {
	name := remotePartial(r.Destination, newID())
	dir := path.Dir(name)
	if err := fs.client.Mkdir(dir); err != nil {
		return nil, err
	}
	if err := fs.client.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	if err := fs.privateDir(dir); err != nil {
		return nil, err
	}
	f, err := fs.open(name, os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return nil, err
	}

	// This random trailer is outside the payload. Only the exclusive creator
	// writes it. Unconfirmed bytes are overwritten in place on resume, without
	// truncating a file identified merely by a matching prefix.
	nonce := newID()
	if n, e := f.WriteAt([]byte(nonce), r.Size); e != nil || n != len(nonce) {
		f.Close()
		if e != nil {
			return nil, e
		}
		return nil, io.ErrShortWrite
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	owner, err := identity(st)
	if err != nil {
		f.Close()
		return nil, err
	}
	r.Temp, r.Owner, r.Nonce, r.RenameStage = name, owner, nonce, true
	return f, nil
}

func (r *record) checkTrailer(f file) error {
	if r.Nonce == "" {
		return errStage
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if err = r.owns(st); err != nil {
		return err
	}
	if st.Size() != r.Size+int64(len(r.Nonce)) {
		return errStage
	}
	buf := make([]byte, len(r.Nonce))
	n, err := f.ReadAt(buf, r.Size)
	if err != nil {
		return err
	}
	if n != len(buf) || string(buf) != r.Nonce {
		return errStage
	}
	return nil
}

// Legacy uploads have no portable inode or link count. Their
// independent private link also detects a byte-for-byte copy of the trailer.
// Change only the witness timestamp, then observe the transition through
// the open payload handle. A substituted payload is never modified.
func (fs filesystem) checkWitness(r *record, f file) error {
	if !validHex(r.Witness, 32) {
		return errStage
	}
	name := path.Join(path.Dir(r.Temp), r.Witness)
	st, err := fs.stat(name)
	if err != nil {
		return err
	}
	if err = r.owns(st); err != nil {
		return err
	}
	w, err := fs.open(name, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer w.Close()
	if r.Sealed {
		if st.Size() != r.Size {
			return errStage
		}
	} else if err = r.checkTrailer(w); err != nil {
		return err
	}
	original := st.ModTime()
	current, err := f.Stat()
	if err != nil {
		return err
	}
	if !current.ModTime().Equal(original) {
		return errStage
	}
	probe := original.Add(-time.Second)
	if err = fs.client.Chtimes(name, original, probe); err != nil {
		return err
	}
	changed, e := f.Stat()
	if err = fs.client.Chtimes(name, original, original); err != nil {
		return err
	}
	if e != nil {
		return e
	}
	if !changed.ModTime().Equal(probe) {
		return errStage
	}
	return nil
}

func (fs filesystem) remoteHandle(r *record) (file, error) {
	if r.Nonce == "" {
		return nil, errStage
	}
	if err := fs.privateDir(path.Dir(r.Temp)); err != nil {
		return nil, err
	}
	st, err := fs.stat(r.Temp)
	if err != nil {
		return nil, err
	}
	if err = r.owns(st); err != nil {
		return nil, err
	}
	f, err := fs.open(r.Temp, os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if err = r.checkTrailer(f); err == nil && r.RenameStage {
		// A normal private stage contains exactly one entry. Reject unexpected
		// names, including displaced payloads, before any resumed writes.
		var entries []os.FileInfo
		entries, err = fs.client.ReadDir(path.Dir(r.Temp))
		if err == nil && (len(entries) != 1 || entries[0].Name() != "payload") {
			err = errStage
		}
	} else if err == nil {
		err = fs.checkWitness(r, f)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// The barrier has persisted both the completed digest and commit intent.
// Strip the marker only through the same verified handle. An interrupted
// trim can therefore be recognized without ever resuming payload writes.
func (fs filesystem) seal(ctx context.Context, r *record) error {
	if r.Sealed {
		return errStage
	}
	f, err := fs.remoteHandle(r)
	if err != nil {
		return err
	}
	err = ctx.Err()
	if err == nil {
		err = f.Truncate(r.Size)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	r.Sealed = true
	return closeErr
}

// The commit barrier persists Temp, Existing, ExistingModified and Replace
// before this name can exist. Its presence inside the private stage is the
// recovery marker. Only the verified pinned name is used for restoration.
func (r *record) guardName() string { return path.Join(path.Dir(r.Temp), "approved-"+r.Nonce) }

func (fs filesystem) recoverGuard(ctx context.Context, r *record) error {
	if !r.Replace || r.Existing == nil || !validHex(r.Nonce, 32) {
		return nil
	}
	name := r.guardName()
	st, err := fs.stat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = fs.privateDir(path.Dir(name)); err != nil {
		return err
	}
	original := r.ExistingModified
	probed := st.ModTime().Equal(original.Add(-time.Second))
	if !st.Mode().IsRegular() || st.Size() != r.ExistingSize || !probed && !st.ModTime().Equal(original) {
		return errStage
	}
	v, err := fs.version(ctx, name, st)
	if err != nil {
		return err
	}
	if *v != *r.Existing {
		return errStage
	}
	if probed {
		attrs, ok := st.Sys().(*sftp.FileStat)
		if !ok {
			return errStage
		}
		if err = fs.client.Chtimes(name, time.Unix(int64(attrs.Atime), 0), original); err != nil {
			return err
		}
	}
	return fs.client.Remove(name)
}

func (fs filesystem) checkSealedName(r *record) error {
	if err := fs.privateDir(path.Dir(r.Temp)); err != nil {
		return err
	}
	st, err := fs.stat(r.Temp)
	if err != nil {
		return err
	}
	if err = r.owns(st); err != nil {
		return err
	}
	if st.Size() != r.Size {
		return errStage
	}
	return nil
}

func (fs filesystem) publishRemote(ctx context.Context, r *record, persist, progress func() error) error {
	if !r.Sealed || r.Nonce == "" {
		return errStage
	}
	if err := fs.checkSealedName(r); err != nil {
		return err
	}
	if !r.RenameStage {
		// M4 checkpoints also bind the payload to an independent name.
		f, err := fs.open(r.Temp, os.O_RDONLY)
		if err != nil {
			return err
		}
		if err = errors.Join(fs.checkWitness(r, f), f.Close()); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.Replace {
		return errRemoteReplace
	}
	if r.approved != nil {
		return fs.replaceUpload(ctx, r, persist, progress)
	}
	if err := fs.conflict(ctx, r); err != nil {
		if errors.Is(err, errConflict) {
			r.Committing = false
		}
		return err
	}
	// An editor snapshot must only create a new name. Prefer an
	// exclusive link even on servers whose ordinary rename can race.
	publish := fs.client.Rename
	if r.ExpectedDigest != "" && r.RenameStage && remote.SupportsHardlink(fs.client) {
		r.LinkCommit = true
		if err := persist(); err != nil {
			r.LinkCommit = false // no request was sent
			return err
		}
		if err := fs.checkSealedName(r); err != nil {
			r.LinkCommit = false
			return err
		}
		publish = fs.client.Link
	}
	if err := publish(r.Temp, r.Destination); err != nil {
		// A malformed or truncated reply can also hide a successful link.
		var status *sftp.StatusError
		rejected := errors.As(err, &status) || errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist)
		if !networkError(err) && ctx.Err() == nil && (!r.LinkCommit || rejected) {
			r.LinkCommit = false
			if conflict := fs.conflict(ctx, r); errors.Is(conflict, errConflict) {
				r.Committing = false
				return conflict
			}
		}
		return fs.writeError(err)
	}
	r.Published = true
	if err := persist(); err != nil {
		return err
	}
	final, err := fs.stat(r.Destination)
	if err != nil {
		return err
	}
	if err = r.owns(final); err != nil {
		return err
	}
	if final.Size() != r.Size {
		return errStage
	}
	r.Phase = CheckCleanup
	if err := progress(); err != nil {
		return err
	}
	return fs.cleanStage(ctx, r)
}

// Commit the cleanup-only phase before the first removal. Even if the
// process exits mid-cleanup a retry can never publish this payload again.
func (fs filesystem) markPublished(ctx context.Context, r *record, persist func() error) error {
	r.Published, r.Sealed = true, true
	if err := persist(); err != nil {
		return err
	}
	return fs.cleanStage(ctx, r)
}

// Propagate cleanup failures with the commit intent still set. A retry
// verifies the publication again and skips names already removed.
func (fs filesystem) cleanStage(ctx context.Context, r *record) (err error) {
	defer func() {
		if err != nil {
			err = errors.Join(errors.New("published file, staging cleanup incomplete"), err)
		}
	}()
	dir := path.Dir(r.Temp)
	if err := fs.privateDir(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var names []string
	if r.Replacement == nil && !r.Replace && (!r.RenameStage || r.LinkCommit) {
		names = append(names, r.Temp)
	}
	if r.Witness != "" {
		names = append(names, path.Join(dir, r.Witness))
	}
	for _, name := range names {
		if r.Replacement != nil {
			err = fs.verifyReplacement(ctx, r, name)
		} else {
			err = fs.verify(ctx, name, r, false)
		}
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := fs.client.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := fs.client.RemoveDirectory(dir); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
