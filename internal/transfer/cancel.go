package transfer

import (
	"context"
	"errors"
	"os"
	"path"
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
		j.Offset > 0 && j.Temp != "" && (!j.Upload || j.createdHere && validHex(j.Nonce, 32) && j.RenameStage)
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
	if !r.createdHere || !r.RenameStage || !validHex(r.Nonce, 32) || dir == r.Destination ||
		path.Base(r.Temp) != "payload" || path.Dir(dir) != path.Dir(r.Destination) {
		return errStage
	}
	if err = fs.privateDir(dir); err != nil {
		return err
	}
	// Only the live creator can rotate the marker. Never trust a copied
	// marker alone as proof for deletion.
	if err = r.checkTrailer(out); err != nil {
		return err
	}
	if err = fs.confirmMarker(ctx, r, r.Temp); err != nil {
		return err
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
	if err = fs.confirmMarker(ctx, &proof, r.Temp); err != nil {
		return err
	}
	if err = fs.client.Remove(r.Temp); err != nil {
		return err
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
