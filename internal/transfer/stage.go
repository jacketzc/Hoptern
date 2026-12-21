package transfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"time"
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
	var witness string
	if _, ok := fs.client.HasExtension("hardlink@openssh.com"); ok {
		witness = newID()
		if err = fs.client.Link(name, path.Join(dir, witness)); err != nil {
			f.Close()
			return nil, err
		}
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
	if r.Witness == "" {
		return nil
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
