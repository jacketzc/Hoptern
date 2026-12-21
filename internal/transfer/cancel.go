package transfer

import (
	"context"
	"errors"
	"os"
	"path"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	CancelChecking   = "verifying temporary files before removal"
	CancelRemoved    = "canceled, verified temporary files removed"
	CancelIncomplete = "canceled, cleanup incomplete or ownership uncertain; remaining temporary files retained"
)

var (
	errDiscard   = errors.New("cancel and verify staging")
	errDiscarded = errors.New(CancelRemoved)
)

func (j *job) canClean() bool {
	return j.cancel != nil && j.State == Running && !j.Directory && !j.mismatch && !j.Committing && !j.Published && !j.Sealed &&
		j.Offset > 0 && j.Temp != "" && (!j.Upload || j.createdHere && validHex(j.Nonce, 32) && validHex(j.Witness, 32))
}

// Only the live payload writer may discard its own partial. Do not acquire
// another lease for cancellation, or follow a recovered path after restart.
func (fs filesystem) discard(ctx context.Context, r *record, out file) error {
	snapshot := *r
	snapshot.Target = redact(snapshot.Target)
	if !snapshot.valid() {
		return errStage
	}
	if ctx.Err() != nil || r.Committing || r.Published || r.Sealed || r.Offset <= 0 || r.Temp == r.Destination ||
		(fs.client != nil) != r.Upload || !validHex(r.Digest, 64) {
		return errStage
	}
	if err := fs.checkParents(r.Temp); err != nil {
		return err
	}
	before, err := out.Stat()
	if err != nil {
		return err
	}
	if err = r.owns(before); err != nil {
		return err
	}
	if _, err = prefix(ctx, out, r.Offset, r.Digest); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if !r.Upload {
		return fs.discardLocal(ctx, r, before)
	}

	dir := path.Dir(r.Temp)
	if !r.createdHere || !validHex(r.Witness, 32) || !validHex(r.Nonce, 32) || dir == r.Destination ||
		path.Base(r.Temp) != "payload" || path.Dir(dir) != path.Dir(r.Destination) {
		return errStage
	}
	if err = fs.privateDir(dir); err != nil {
		return err
	}
	// Verify both private names without changing attributes on either
	// path. Rotate the marker only through the still-open writer. A copied
	// nonce (even a clone of both names) cannot answer this fresh challenge.
	names := []string{r.Temp, path.Join(dir, r.Witness)}
	if err = r.checkTrailer(out); err != nil {
		return err
	}
	for _, name := range names {
		if err = fs.confirmMarker(ctx, r, name); err != nil {
			return err
		}
	}
	// Never rotate the marker if the final name might already be an
	// alias. SFTP v3 has no portable link count or device/inode pair.
	if final, e := fs.stat(r.Destination); e == nil {
		if !final.Mode().IsRegular() || final.Size() == before.Size() {
			return errStage
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	proof := *r
	proof.Nonce = newID()
	if err = ctx.Err(); err != nil {
		return err
	}
	if n, e := out.WriteAt([]byte(proof.Nonce), r.Size); e != nil || n != len(proof.Nonce) {
		return errStage
	}
	for _, name := range names {
		if err = fs.confirmMarker(ctx, &proof, name); err != nil {
			return err
		}
	}
	for _, name := range names {
		if err = fs.confirmMarker(ctx, &proof, name); err != nil {
			return err
		}
		if err = fs.client.Remove(name); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return fs.client.RemoveDirectory(dir)
}

func (fs filesystem) confirmMarker(ctx context.Context, r *record, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fs.privateDir(path.Dir(name)); err != nil {
		return err
	}
	st, err := fs.stat(name)
	if err != nil || r.owns(st) != nil || st.Size() != r.Size+int64(len(r.Nonce)) {
		return errStage
	}
	f, err := fs.open(name, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = r.checkTrailer(f); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	st, err = fs.stat(name)
	if err != nil || r.owns(st) != nil || st.Size() != r.Size+int64(len(r.Nonce)) {
		return errStage
	}
	return nil
}

func (fs filesystem) discardLocal(ctx context.Context, r *record, before os.FileInfo) error {
	if before.Size() != r.Offset || path.Dir(r.Temp) != path.Dir(r.Destination) {
		return errStage
	}
	parent, err := fs.open(path.Dir(r.Temp), os.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return err
	}
	defer parent.Close()
	fd := int(parent.(*os.File).Fd())
	name := path.Base(r.Temp)
	var st unix.Stat_t
	if err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if uint64(st.Dev) != r.Owner.Device || st.Ino != r.Owner.Inode || st.Nlink != 1 || st.Size != r.Offset ||
		st.Ctim.Nano() != before.Sys().(*syscall.Stat_t).Ctim.Nano() {
		return errStage
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// A private no-replace claim closes the public-name substitution window.
	claim := ".hoptern-" + newID() + ".discard"
	if err = unix.Renameat2(fd, name, fd, claim, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	var pinned unix.Stat_t
	if err = unix.Fstatat(fd, claim, &pinned, unix.AT_SYMLINK_NOFOLLOW); err != nil ||
		pinned.Dev != st.Dev || pinned.Ino != st.Ino || pinned.Nlink != 1 || pinned.Size != st.Size || ctx.Err() != nil {
		_ = unix.Renameat2(fd, claim, fd, name, unix.RENAME_NOREPLACE)
		return errStage
	}
	if err = unix.Unlinkat(fd, claim, 0); err != nil {
		_ = unix.Renameat2(fd, claim, fd, name, unix.RENAME_NOREPLACE)
	}
	return err
}
