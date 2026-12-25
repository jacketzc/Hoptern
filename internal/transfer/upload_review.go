package transfer

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/pkg/sftp"
)

var errUploadIdentity = errors.New("file connection identity mismatch")
var errUploadChanged = errors.Join(errConflict, errors.New("文件已变化，请重新确认 / File changed, review again"))

type uploadScope struct {
	batch, route, host, jump string
}

func (r *record) scope() uploadScope { return uploadScope{r.Batch, r.Route, r.HostKey, r.JumpKey} }

// Grants are shared only by workers for this live batch. Never put a grant
// in Policy, the manifest or the recovery evidence.
type uploadGrant struct {
	scope   uploadScope
	revoked atomic.Bool
}
type uploadVersion struct {
	Size     int64
	Modified time.Time
	Mode     os.FileMode
	Digest   string
}

func (v uploadVersion) matches(st os.FileInfo) bool {
	return st.Mode().IsRegular() && st.Size() == v.Size && st.ModTime().Equal(v.Modified) && st.Mode().Perm() == v.Mode
}

type uploadApproval struct {
	grant               *uploadGrant
	source, destination string
	local, before       uploadVersion
}

func (r *record) overwriteCandidate() bool {
	return r.Upload && !r.SourceDir && !r.Directory && !r.NameConflict && r.ExpectedDigest == "" && r.EditOriginal == ""
}

func (r *record) authorized() bool {
	a := r.approved
	return a != nil && a.grant.scope == r.scope() && !a.grant.revoked.Load() && a.source == r.Source && a.destination == r.Destination && r.overwriteCandidate()
}

func (j *job) clearReview() {
	j.review = nil
	j.ReviewID = ""
}

func (j *job) revokeUpload() {
	if !j.Upload {
		return
	}
	j.PromptUpload = false
	if j.batchGrant != nil {
		j.batchGrant.revoked.Store(true)
	}
	if j.approved != nil {
		j.approved.grant.revoked.Store(true)
	}
	if j.review != nil {
		j.review.grant.revoked.Store(true)
	}
	j.clearReview()
	j.batchGrant = nil
}

func (j *job) finishReview() {
	if j.reviewDone != nil {
		j.reviewing = false
		j.reviewDone <- j.Task
		close(j.reviewDone)
		j.reviewDone = nil
	}
}

// UploadReviewCurrent rejects results invalidated while the user was on
// another tab. This check never consumes or grants overwrite approval.
func (m *Manager) UploadReviewCurrent(result Task) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.ID == result.ID {
			return !m.closing && !j.mismatch && !m.blocked[j.Target.ID] &&
				j.State == result.State && j.Request == result.Request && j.ReviewID == result.ReviewID &&
				j.Reason == result.Reason && !j.PromptUpload
		}
	}
	return false
}

// DismissUploadReview invalidates only the dialog that was dismissed.
func (m *Manager) DismissUploadReview(id, token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.ID == id && j.ReviewID == token {
			j.clearReview()
			return
		}
	}
}

// Review runs through the normal scheduler, including its lease cancellation,
// admission limits and destination lock. Only the returned one-use ID can
// confirm this exact pair of files.
func (m *Manager) ReviewUpload(id string) (<-chan Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.ID != id {
			continue
		}
		if m.closing || j.State != Conflict || (!j.CanOverwrite && !j.RecheckUpload) || !j.overwriteCandidate() || j.UploadUnavailable || j.mismatch || m.blocked[j.Target.ID] || j.Route != fingerprint(j.Target) || j.Committing {
			break
		}
		j.clearReview()
		done := make(chan Task, 1)
		j.reviewDone, j.reviewing, j.ReviewRequired, j.State = done, true, true, Queued
		m.schedule()
		return done, nil
	}
	return nil, errors.New("upload review unavailable")
}

func (m *Manager) approveUpload(j *job, token string, batch bool) error {
	if m.closing || token == "" || token != j.ReviewID || j.review == nil || j.review.grant.revoked.Load() || j.review.grant.scope != j.scope() ||
		j.State != Conflict || !j.CanOverwrite || !j.overwriteCandidate() || j.mismatch || m.blocked[j.Target.ID] || j.Route != fingerprint(j.Target) {
		return errors.New("请重新核对上传文件 / Review the upload again")
	}
	j.approved, j.State = j.review, Queued
	j.clearReview()
	if batch {
		for _, other := range m.jobs {
			if other == j || other.Batch != j.Batch || other.Route != j.Route || !other.Upload || other.mismatch || terminal(other.State) {
				continue
			}
			// Unstarted jobs may not have a lease yet. tryBatchUpload
			// compares the verified host keys after acquisition.
			other.batchGrant = j.approved.grant
			other.tryBatchUpload()
		}
	}
	m.schedule()
	return nil
}

// Consume batch eligibility once, including on verification failure. A later
// conflict for this path must never authorize a different destination.
func (j *job) tryBatchUpload() {
	g := j.batchGrant
	if j.State != Conflict || !j.CanOverwrite || !j.overwriteCandidate() || j.ReviewRequired || g == nil || g.revoked.Load() || g.scope != j.scope() || j.mismatch {
		return
	}
	j.ReviewRequired = true
	j.approved = &uploadApproval{grant: g, source: j.Source, destination: j.Destination}
	j.State = Queued
}

func (fs filesystem) describeUpload(r *record, st os.FileInfo) {
	r.ExistingSize, r.ExistingModified, r.Replace, r.Existing = st.Size(), st.ModTime(), false, nil
	regular := r.overwriteCandidate() && remoteRegular(st) && st.Size() >= 0
	r.UploadUnavailable = regular && !remote.SupportsPosixRename(fs.client)
	r.CanOverwrite = regular && !r.UploadUnavailable
}

// A restored conflict has no trusted type or extension information. Do
// not read either payload, create a stage or issue a confirmation token.
func (r *record) refreshUpload(dst filesystem, source os.FileInfo) error {
	if err := r.checkSource(source); err != nil {
		return err
	}
	st, err := dst.stat(r.Destination)
	if errors.Is(err, os.ErrNotExist) {
		r.RecheckUpload = false
		return errors.New("目标已不存在，重试以上传新文件 / Destination no longer exists, retry to upload a new file")
	}
	if err != nil {
		return err
	}
	r.RecheckUpload = false
	dst.describeUpload(r, st)
	return errRemoteReplace
}

// Go's FileMode also reports an empty SFTP type field as regular. Require
// explicit POSIX S_IFREG in the v3 permissions attribute.
func remoteRegular(st os.FileInfo) bool {
	attrs, ok := st.Sys().(*sftp.FileStat)
	return ok && attrs.Mode&0170000 == 0100000 && st.Mode().IsRegular()
}

func (fs filesystem) uploadConflict(ctx context.Context, r *record, st os.FileInfo) error {
	fs.describeUpload(r, st)
	if !r.CanOverwrite || r.approved == nil {
		return errRemoteReplace
	}
	if !r.authorized() || !r.approved.before.matches(st) {
		return errUploadChanged
	}
	return ctx.Err()
}

func (fs filesystem) uploadVersion(ctx context.Context, name string, st os.FileInfo) (uploadVersion, error) {
	if !st.Mode().IsRegular() || st.Size() < 0 || fs.client != nil && !remoteRegular(st) {
		return uploadVersion{}, errUploadChanged
	}
	v, err := fs.version(ctx, name, st)
	if err != nil {
		return uploadVersion{}, err
	}
	return uploadVersion{st.Size(), st.ModTime(), st.Mode().Perm(), v.Digest}, nil
}

func (fs filesystem) uploadTarget(ctx context.Context, r *record, st os.FileInfo) (uploadVersion, error) {
	v, err := fs.uploadVersion(ctx, r.Destination, st)
	if err != nil && ctx.Err() == nil && !networkError(err) {
		// Refresh a concurrent change during a long read. A read error
		// without evidence of change must still stop the transfer.
		if now, e := fs.stat(r.Destination); e == nil && (!sameSource(st, now, true) || now.Mode().Perm() != st.Mode().Perm()) {
			fs.describeUpload(r, now)
			return uploadVersion{}, errUploadChanged
		}
	}
	return v, err
}

func (r *record) prepareOverwrite(ctx context.Context, src, dst filesystem, info os.FileInfo, publish func() error) error {
	if err := r.checkSource(info); err != nil {
		return err
	}
	r.Phase = CheckOverwrite
	if err := publish(); err != nil {
		return err
	}
	st, err := dst.stat(r.Destination)
	if errors.Is(err, os.ErrNotExist) {
		r.approved = nil
		return nil
	}
	if err != nil {
		return err
	}
	// A batch grants one fresh review per path. Individual confirmations
	// already have a digest pair and must compare against it, never refresh it.
	approved := r.approved
	changed := r.ExistingSize != st.Size() || !r.ExistingModified.Equal(st.ModTime())
	dst.describeUpload(r, st)
	if !r.CanOverwrite {
		return errRemoteReplace
	}
	if !r.reviewing && (changed || !r.authorized()) {
		return errUploadChanged
	}
	local, err := src.uploadVersion(ctx, r.Source, info)
	if err != nil {
		return err
	}
	before, err := dst.uploadTarget(ctx, r, st)
	if err != nil {
		return err
	}
	if r.reviewing {
		g := &uploadGrant{scope: r.scope()}
		r.review = &uploadApproval{g, r.Source, r.Destination, local, before}
		r.ReviewID = newID()
		return errConflict
	}
	a := *approved
	r.approved = &a
	if !r.authorized() {
		return errUploadChanged
	}
	if a.before.Digest == "" {
		a.local, a.before = local, before
	} else if a.local != local || a.before != before {
		return errUploadChanged
	}
	return nil
}
