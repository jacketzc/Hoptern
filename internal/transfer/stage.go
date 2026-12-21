package transfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"time"

	"github.com/pkg/sftp"
)

var errStage = errors.New("cannot prove ownership of remote staging file, choose a new name to restart")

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
	if _, ok := fs.client.HasExtension("hardlink@openssh.com"); !ok {
		return nil, errNoReplace
	}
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
	witness := newID()
	if err = fs.client.Link(name, path.Join(dir, witness)); err != nil {
		f.Close()
		return nil, err
	}
	r.Temp, r.Owner, r.Nonce, r.Witness = name, owner, nonce, witness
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

// SFTP v3 has no inode or link count. Where hardlinks are supported, an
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
	if err = r.checkTrailer(f); err == nil {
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
		if err := fs.verify(ctx, r.Temp, r, false); err != nil {
			return err
		}
		f, err := fs.open(r.Temp, os.O_RDONLY)
		if err != nil {
			return err
		}
		defer f.Close()
		return fs.checkWitness(r, f)
	}
	f, err := fs.remoteHandle(r)
	if err != nil {
		return err
	}
	if _, err = prefix(ctx, f, r.Size, r.Digest); err == nil {
		err = ctx.Err()
	}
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

// Revalidate through a second name after the potentially long digest read.
// Observe both transitions: a coincident timestamp alone cannot prove identity.
// Keep the durable marker if the connection drops at any point.
func (fs filesystem) guardOverwrite(ctx context.Context, r *record) (err error) {
	if r.Existing == nil {
		return errStage
	}
	guard := r.guardName()
	if err = fs.client.Link(r.Destination, guard); err != nil {
		return err
	}
	renew := func() error {
		// Link succeeded exclusively in our private stage. No probe is pending.
		if err := fs.client.Remove(guard); err != nil {
			return err
		}
		r.Replace, r.Committing, r.Existing = false, false, nil
		if err := fs.conflict(ctx, r); err != nil && !errors.Is(err, errConflict) {
			return err
		}
		return errors.Join(errConflict, errors.New("destination changed before replacement, review again"))
	}
	// Rehash the payload after pinning, then verify the latest pinned
	// version immediately before probing. Keep the pin through publication.
	if err = fs.checkSealedName(r); err != nil {
		return err
	}
	if err = fs.seal(ctx, r); err != nil {
		return err
	}
	old, err := fs.stat(guard)
	if err != nil {
		return err
	}
	if !old.Mode().IsRegular() || old.Size() != r.ExistingSize || !old.ModTime().Equal(r.ExistingModified) {
		return renew()
	}
	v, err := fs.version(ctx, guard, old)
	if err != nil {
		if ctx.Err() == nil && !networkError(err) {
			return renew()
		}
		return err
	}
	if *v != *r.Existing {
		return renew()
	}
	st, ok := old.Sys().(*sftp.FileStat)
	if !ok {
		return errStage
	}
	atime := time.Unix(int64(st.Atime), 0)
	original := old.ModTime()
	probe := original.Add(-time.Second)
	if err = fs.client.Chtimes(guard, atime, probe); err != nil {
		return err
	}
	observed, readErr := fs.stat(r.Destination)
	if err = fs.client.Chtimes(guard, atime, original); err != nil {
		return err
	}
	restored, restoreErr := fs.stat(r.Destination)
	if readErr != nil {
		return readErr
	}
	if restoreErr != nil {
		return restoreErr
	}
	matches := func(info os.FileInfo, stamp time.Time) bool {
		return info.Mode().IsRegular() && info.Size() == old.Size() && info.ModTime().Equal(stamp)
	}
	if !matches(observed, probe) || !matches(restored, original) {
		return renew()
	}
	// Keep the approved original until the published payload verifies.
	return nil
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

func (fs filesystem) publishRemote(ctx context.Context, r *record) error {
	if !r.Sealed || r.Nonce == "" {
		return errStage
	}
	dir := path.Dir(r.Temp)
	if err := fs.privateDir(dir); err != nil {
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
	if err = ctx.Err(); err != nil {
		return err
	}
	// The final destination scan can take time. Reopen the sealed stage
	// afterwards and verify both contents and independent hard-link identity.
	if err := fs.seal(ctx, r); err != nil {
		return err
	}
	if r.Replace {
		err = fs.guardOverwrite(ctx, r)
		if err != nil {
			return err
		}
	}
	// Rebind the payload name after the potentially long overwrite check.
	if err = fs.checkSealedName(r); err != nil {
		return err
	}
	f, err := fs.open(r.Temp, os.O_RDONLY)
	if err != nil {
		return err
	}
	err = fs.checkWitness(r, f)
	f.Close()
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = fs.checkSealedName(r); err != nil {
		return err
	}
	if r.Replace {
		if err := fs.client.PosixRename(r.Temp, r.Destination); err != nil {
			return err
		}
	} else {
		if err := fs.client.Link(r.Temp, r.Destination); err != nil {
			return err
		}
	}
	// Publication succeeded. Cleanup is confined to private staging. A
	// failed check leaves the entry intact and never retries publication.
	if err = fs.verify(ctx, r.Destination, r, false); err != nil {
		return err
	}
	if err = fs.recoverGuard(ctx, r); err != nil {
		return err
	}
	fs.cleanStage(ctx, r)
	return nil
}

func (fs filesystem) cleanStage(ctx context.Context, r *record) {
	dir := path.Dir(r.Temp)
	if fs.privateDir(dir) != nil {
		return
	}
	var names []string
	if !r.Replace {
		names = append(names, r.Temp)
	}
	if r.Witness != "" {
		names = append(names, path.Join(dir, r.Witness))
	}
	for _, name := range names {
		if fs.verify(ctx, name, r, false) != nil {
			return
		}
		if fs.client.Remove(name) != nil {
			return
		}
	}
	_ = fs.client.RemoveDirectory(dir)
}
