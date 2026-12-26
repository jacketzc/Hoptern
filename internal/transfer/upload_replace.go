package transfer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"time"

	"github.com/pkg/sftp"
)

// This evidence can reconcile a rename, but cannot authorize one. The
// record supplies the route, names, owner, nonce, payload size and digest.
type replacementIntent struct {
	Before         uploadVersion
	StagedModified time.Time
	Attempted      bool
	Verified       bool
}

var errReplacementUnknown = errors.New("覆盖结果待确认，保留暂存目录 / Replacement unconfirmed, staging retained")
var errReplacementFailed = errors.New("服务器拒绝覆盖 / Server rejected replacement")

func (r *record) matchesPayload(st os.FileInfo, mode os.FileMode) bool {
	attrs, ok := st.Sys().(*sftp.FileStat)
	return ok && remoteRegular(st) && st.Mode() == mode && attrs.UID == r.Owner.UID && attrs.GID == r.Owner.GID &&
		st.Size() == r.Size && st.ModTime().Equal(r.Replacement.StagedModified)
}

// Re-open only a verified, sealed private payload. Verify its bytes through
// the handle before changing any mode bits, including during recovery.
func (fs filesystem) stageMode(ctx context.Context, r *record, reset bool) error {
	if err := fs.privateDir(path.Dir(r.Temp)); err != nil {
		return err
	}
	info, err := fs.stat(r.Temp)
	if err != nil {
		return err
	}
	mode := r.Replacement.Before.Mode
	want := mode
	if reset {
		want = 0600
	}
	if !r.matchesPayload(info, 0600) && !(reset && r.matchesPayload(info, mode)) {
		return errStage
	}
	f, err := fs.open(r.Temp, os.O_RDONLY)
	if err != nil {
		return err
	}
	verify := func(mode os.FileMode) error {
		st, e := f.Stat()
		if e != nil {
			return e
		}
		if !r.matchesPayload(st, mode) {
			return errStage
		}
		_, e = fullDigest(ctx, f, r.Size, r.Digest)
		return e
	}
	err = verify(info.Mode())
	if err == nil && info.Mode() != want {
		if err = f.Chmod(want); err == nil {
			err = verify(want)
		}
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	st, err := fs.stat(r.Temp)
	if err != nil {
		return err
	}
	if !r.matchesPayload(st, want) {
		return errStage
	}
	return nil
}

func (fs filesystem) verifyReplacement(ctx context.Context, r *record, name string) error {
	st, err := fs.stat(name)
	if err != nil {
		return err
	}
	if !r.matchesPayload(st, r.Replacement.Before.Mode) {
		return errStage
	}
	version, err := fs.version(ctx, name, st)
	if err != nil {
		return err
	}
	if version.Digest != r.Digest {
		return errStage
	}
	return nil
}

func (r *record) checkApprovedSource(ctx context.Context) error {
	src := filesystem{}
	if err := src.checkParents(r.Source); err != nil {
		return err
	}
	source, err := src.stat(r.Source)
	if err != nil {
		return err
	}
	if !r.approved.local.matches(source) {
		return errUploadChanged
	}
	local, err := src.uploadVersion(ctx, r.Source, source)
	if err != nil {
		return err
	}
	if local != r.approved.local {
		return errUploadChanged
	}
	return nil
}

// A confirmed absence is different from a failed verification of an
// existing file. Only the former can take the ordinary upload path.
func (fs filesystem) checkApprovedPair(ctx context.Context, r *record) (missing bool, err error) {
	if err = r.checkApprovedSource(ctx); err != nil {
		return false, err
	}
	if err = fs.checkParents(r.Destination); err != nil {
		return false, err
	}
	st, err := fs.stat(r.Destination)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if err = fs.uploadConflict(ctx, r, st); err != nil {
		return false, err
	}
	current, err := fs.uploadTarget(ctx, r, st)
	if err == nil && current != r.Replacement.Before {
		err = errUploadChanged
	}
	return false, err
}

func (fs filesystem) replaceUpload(ctx context.Context, r *record, persist, progress func() error) error {
	if !r.authorized() || r.approved.local.Digest != r.Digest {
		r.Committing = false
		return errUploadChanged
	}
	r.Phase = CheckOverwrite
	if err := progress(); err != nil {
		return err
	}
	st, err := fs.stat(r.Temp)
	if err != nil {
		return err
	}
	intent := replacementIntent{Before: r.approved.before, StagedModified: st.ModTime()}
	r.Replacement = &intent
	if err = persist(); err != nil {
		return err
	}
	if err = fs.stageMode(ctx, r, false); err != nil {
		return fs.writeError(fmt.Errorf("cannot verify staging permissions or contents: %w", err))
	}

	// Save both copies before the final checks. A crash from here on must
	// reconcile the two names first, even if no request actually went out.
	attempt := intent
	attempt.Attempted = true
	r.Replacement = &attempt
	sent := false
	defer func() {
		// A local verification error is a definite non-publication.
		if !sent && r.Replacement == &attempt {
			r.Replacement = &intent
		}
	}()
	if err = persist(); err != nil {
		return err
	}
	if err = fs.checkParents(r.Temp); err != nil {
		return err
	}
	if err = fs.privateDir(path.Dir(r.Temp)); err != nil {
		return err
	}
	if err = fs.verifyReplacement(ctx, r, r.Temp); err != nil {
		return err
	}
	missing, err := fs.checkApprovedPair(ctx, r)
	if !missing && err == nil {
		st, err = fs.stat(r.Temp)
		if err != nil {
			return err
		}
		if !r.matchesPayload(st, intent.Before.Mode) {
			return errStage
		}
		r.Phase = Replacing
		if err = progress(); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if !r.authorized() {
			err = errUploadChanged
		}
	}
	if missing || errors.Is(err, errConflict) {
		if e := fs.stageMode(ctx, r, true); e != nil {
			return e
		}
		r.Replacement, r.approved = nil, nil
		if !missing {
			r.Committing = false
			return err
		}
		// A vanished target gets exactly the ordinary new-name checks.
		if err = persist(); err != nil {
			return err
		}
		return fs.publishRemote(ctx, r, persist, progress)
	}
	if err != nil {
		return err
	}
	// SFTP has no compare-and-swap by file identity. Keep the unavoidable
	// interval between final path checks and the one atomic rename short.
	sent = true
	if err = fs.client.PosixRename(r.Temp, r.Destination); err != nil {
		var status *sftp.StatusError
		if !networkError(err) && (errors.As(err, &status) || errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist)) {
			r.Replacement = &intent
			// Reselection is safe only after a definite refusal. A lost
			// acknowledgement must still reconcile the original destination.
			return fs.writeError(errors.Join(errReplacementFailed, err))
		}
		return errors.Join(errReplacementUnknown, err)
	}
	r.Published = true
	return fs.finishReplacement(ctx, r, persist, progress)
}

func (fs filesystem) finishReplacement(ctx context.Context, r *record, persist, progress func() error) error {
	if err := persist(); err != nil {
		return err
	}
	if r.Replacement.Verified {
		return fs.cleanStage(ctx, r)
	}
	if err := fs.verifyReplacement(ctx, r, r.Destination); err != nil {
		return fmt.Errorf("replacement acknowledged, cannot verify destination: %w", err)
	}
	verified := *r.Replacement
	verified.Verified = true
	r.Replacement = &verified
	if err := persist(); err != nil {
		return err
	}
	r.Phase = CheckCleanup
	if err := progress(); err != nil {
		return err
	}
	return fs.cleanStage(ctx, r)
}

func (fs filesystem) recoverReplacement(ctx context.Context, r *record, persist func() error) (bool, error) {
	r.approved = nil
	if r.Published {
		return true, fs.finishReplacement(ctx, r, persist, func() error { return nil })
	}
	dir := path.Dir(r.Temp)
	if err := fs.privateDir(dir); err != nil {
		return false, errors.Join(errReplacementUnknown, err)
	}
	_, err := fs.stat(r.Temp)
	switch {
	case err == nil:
		// POSIX rename consumes its source. An intact private payload can
		// only return to conflict resolution, never straight to replacement.
		final, e := fs.stat(r.Destination)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return false, errors.Join(errReplacementUnknown, e)
		}
		if e == nil && r.Replacement.Attempted && r.matchesPayload(final, r.Replacement.Before.Mode) {
			// Two matching names may alias. Do not chmod either one.
			v, e := fs.version(ctx, r.Destination, final)
			if e != nil || v.Digest == r.Digest {
				return false, errors.Join(errReplacementUnknown, e)
			}
		}
		if err = fs.stageMode(ctx, r, true); err != nil {
			return false, errors.Join(errReplacementUnknown, err)
		}
		r.Replacement, r.Committing = nil, false
		if err = persist(); err != nil {
			return false, err
		}
		return false, nil
	case !errors.Is(err, os.ErrNotExist) || !r.Replacement.Attempted:
		return false, errors.Join(errReplacementUnknown, err)
	}
	if err = fs.verifyReplacement(ctx, r, r.Destination); err != nil {
		return false, errors.Join(errReplacementUnknown, err)
	}
	before := r.Replacement.Before
	if before.Size == r.Size && before.Digest == r.Digest && before.Modified.Equal(r.Replacement.StagedModified) {
		return false, errReplacementUnknown
	}
	verified := *r.Replacement
	verified.Verified = true
	r.Replacement = &verified
	return true, fs.markPublished(ctx, r, persist)
}
