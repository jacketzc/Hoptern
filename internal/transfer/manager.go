package transfer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/pkg/sftp"
)

type record struct {
	Task
	Temp, Digest        string
	Sealed              bool                `json:",omitempty"`
	Nonce               string              `json:",omitempty"`
	RenameStage         bool                `json:",omitempty"`
	Witness             string              `json:",omitempty"`
	Existing            *destinationVersion `json:",omitempty"`
	Route               string
	Replace, Committing bool
	Published           bool `json:",omitempty"`
	LinkCommit          bool `json:",omitempty"` // persisted before exclusive editor publication
	Owner               objectID
	Scanned             bool
	PausedBy            string
	Policy              string
	RecheckLocal        bool               `json:",omitempty"`
	RescanLocal         bool               `json:",omitempty"`
	Replacement         *replacementIntent `json:",omitempty"`
	ReviewRequired      bool               `json:",omitempty"` // denies batch grants, including after restart
	reviewing           bool
	review, approved    *uploadApproval
	createdHere         bool // only true on the exclusive creator attempt
}

type job struct {
	record
	cancel     context.CancelFunc
	retry      *time.Timer
	failures   int
	mismatch   bool
	discard    bool
	reviewDone chan Task
	batchGrant *uploadGrant
}

// Manager owns all mutable queue state. Workers operate on private copies,
// publishing checkpoints under mu. No filesystem or lease calls hold mu.
type Manager struct {
	mu              sync.Mutex
	acquire         Acquire
	jobs            []*job
	blocked         map[string]bool
	closing         bool
	done            chan struct{}
	limit           int64
	global, perHost int
	next            time.Time
	dir             string
	dirty, drained  chan struct{}
	barrier         chan chan error
	closeErr        error
}

func New(dir string, acquire Acquire) (*Manager, error) {
	if acquire == nil {
		return nil, errors.New("missing file connection provider")
	}
	if dir == "" {
		return nil, errors.New("missing transfer storage directory")
	}
	m := &Manager{global: 4, perHost: 2, acquire: acquire, blocked: make(map[string]bool), done: make(chan struct{}),
		dir: filepath.Join(dir, "transfers"), dirty: make(chan struct{}, 1), drained: make(chan struct{}), barrier: make(chan chan error)}
	if err := m.load(); err != nil {
		return nil, err
	}
	if m.cancelSkippedRescans() {
		m.settleDirectories()
	}
	go m.writer()
	return m, nil
}

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func newJob(r Request, batch, parent, route string) *job {
	return &job{record: record{Route: route, Task: Task{
		Request: r, ID: newID(), Batch: batch, Parent: parent, State: Queued,
		VerifiedOffset: -1, FirstWriteOffset: -1,
	}}}
}

func (m *Manager) Enqueue(requests []Request) error {
	_, err := m.enqueue(requests)
	return err
}

// EnqueueTracked returns the stable task ID before a caller starts observing
// progress. Matching by pathname is ambiguous across consecutive saves.
func (m *Manager) EnqueueTracked(request Request) (string, error) {
	return m.enqueue([]Request{request})
}

func (m *Manager) enqueue(requests []Request) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return "", os.ErrClosed
	}
	for _, r := range requests {
		if r.Target.ID == "" || !r.validPaths() {
			return "", errors.New("invalid transfer target or absolute path")
		}
		if m.blocked[r.Target.ID] {
			return "", errors.New("reconnect before transferring")
		}
	}
	batch := newID()
	var id string
	jobs := make([]*job, 0, len(requests))
	for _, r := range requests {
		j := newJob(r, batch, "", fingerprint(r.Target))
		jobs = append(jobs, j)
		id = j.ID
	}
	m.appendJobs(jobs, batch)
	m.schedule()
	return id, nil
}

func (m *Manager) Snapshot() []Task {
	m.mu.Lock()
	out := make([]Task, len(m.jobs))
	for i, j := range m.jobs {
		out[i] = j.Task
		out[i].ReviewID = ""
		out[i].InCommit = j.Committing || j.Published
		out[i].ReplacementPending = j.Replacement != nil && j.Replacement.Attempted && !j.Replacement.Verified
		out[i].ReplacementDone = j.Replacement != nil && j.Replacement.Verified
		out[i].CanClean = j.canClean() && !m.blocked[j.Target.ID] && !m.closing
	}
	m.mu.Unlock()
	aggregate(out)
	return out
}

// TakeUploadConflict consumes a single prompt, never the conflict itself.
// The UI may hold an older snapshot while another dialog or batch is active.
func (m *Manager) TakeUploadConflict(task Task) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.ID != task.ID {
			continue
		}
		if m.closing || j.mismatch || m.blocked[j.Target.ID] || !j.PromptUpload ||
			j.State != Conflict || task.State != Conflict || j.Request != task.Request ||
			j.Reason != task.Reason || j.ExistingSize != task.ExistingSize || !j.ExistingModified.Equal(task.ExistingModified) {
			return false
		}
		j.PromptUpload = false
		return true
	}
	return false
}

var errNameConflict = errors.Join(errConflict, errors.New("文件名无效或重名，请改名或跳过 / Invalid or duplicate name, rename or skip"))

// Queued names are reserved even while paused. Completed uploads only
// reserve their names for later work in the same batch.
func (j *job) reservesUpload(batch string) bool {
	return j.Upload && j.State != Canceled && (j.State != Completed || j.Batch == batch)
}

// Enqueue and directory scans check reservations under the same lock as
// rename and worker checkpoints. Only loading a multi-batch manifest into
// an empty queue passes an empty batch ID.
func (m *Manager) appendJobs(incoming []*job, batch string) {
	type uploadName struct{ batch, host, path string }
	names := make(map[uploadName]*job)
	for _, j := range incoming {
		if !j.Upload || j.State == Canceled {
			continue
		}
		key := uploadName{j.Batch, j.Target.ID, j.Destination}
		if prior := names[key]; prior != nil {
			prior.blockDuplicate()
			j.blockDuplicate()
		}
		names[key] = j
	}
	if batch != "" && len(names) != 0 {
		for _, prior := range m.jobs {
			if !prior.reservesUpload(batch) {
				continue
			}
			if j := names[uploadName{batch, prior.Target.ID, prior.Destination}]; j != nil {
				// Don't interrupt a separate batch which got here first.
				if prior.Batch == batch {
					prior.blockDuplicate()
				}
				j.blockDuplicate()
			}
		}
	}
	m.jobs = append(m.jobs, incoming...)
}

func (j *job) blockDuplicate() {
	// Never interrupt a commit or discard its reconciliation evidence.
	// A directory which already has children also keeps its original name.
	if terminal(j.State) || j.Committing || j.Directory {
		return
	}
	j.NameConflict, j.CanOverwrite, j.UploadUnavailable = true, false, false
	refreshOnly := j.RecheckUpload
	j.RecheckUpload = false
	j.clearReview()
	j.approved, j.batchGrant = nil, nil
	if j.State == Conflict || active(j.State) && (j.cancel != nil || j.reviewDone != nil) {
		// Cancel the worker's private snapshot before it can publish its
		// next checkpoint. Other names may still use the batch grant.
		if j.State != Conflict {
			j.PromptUpload = !refreshOnly && j.needsUploadPrompt()
		}
		j.stop(Conflict, errNameConflict.Error())
	}
}

// ReviewUpload owns its follow-up dialog. Edited copies use their own flow.
func (j *job) needsUploadPrompt() bool {
	return j.Upload && j.reviewDone == nil && j.ExpectedDigest == "" && j.EditOriginal == ""
}

// A directory may be canceled while a child is crossing the commit
// barrier. Both clearing and persistence must retain that child's ancestry.
func (m *Manager) retainedTrees() map[string]bool {
	// A late directory scan can still discover a second source for a
	// completed upload. Keep its name reserved across Clear and restart.
	scanning := make(map[string]bool)
	for _, j := range m.jobs {
		if j.Upload && j.SourceDir && !j.Scanned && !terminal(j.State) {
			scanning[j.Batch] = true
		}
	}
	retained := make(map[string]bool)
	for i := len(m.jobs) - 1; i >= 0; i-- {
		j := m.jobs[i]
		if !terminal(j.State) || j.cancel != nil || retained[j.ID] || j.Upload && j.State == Completed && scanning[j.Batch] {
			retained[j.ID] = true
			if j.Parent != "" {
				retained[j.Parent] = true
			}
		}
	}
	return retained
}

func (m *Manager) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	retained := m.retainedTrees()
	keep := m.jobs[:0]
	for _, j := range m.jobs {
		if retained[j.ID] || retained[j.Parent] {
			retained[j.ID] = true
			keep = append(keep, j)
		}
	}
	clear(m.jobs[len(keep):])
	m.jobs = keep
}

// SetConcurrency changes admission only. Existing workers retain their slots
// and destination locks until they finish.
func (m *Manager) SetConcurrency(global, perHost int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing || global < 1 || perHost < 1 || (m.global == global && m.perHost == perHost) {
		return
	}
	m.global, m.perHost = global, perHost
	m.schedule()
}

func (m *Manager) SetLimit(n int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.limit = max(0, n)
	m.next = time.Time{}
	m.changed()
}

func (m *Manager) Limit() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.limit
}

// Reserve a short slice of the shared payload budget. Verification reads
// do not move the payload clock or contribute to the displayed speed.
func (m *Manager) budget(ctx context.Context, n int) (int, error) {
	m.mu.Lock()
	limit := m.limit
	if limit == 0 {
		m.mu.Unlock()
		return n, ctx.Err()
	}
	n = int(min(int64(n), max(1, limit/20)))
	now := time.Now()
	if m.next.Before(now) {
		m.next = now
	}
	wait := m.next.Sub(now)
	m.next = m.next.Add(time.Duration(int64(n) * int64(time.Second) / limit))
	m.mu.Unlock()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(wait):
		return n, nil
	}
}

func (j *job) stop(state, why string) {
	if j.retry != nil {
		j.retry.Stop()
		j.retry = nil
	}
	j.State, j.Reason, j.Speed = state, why, 0
	j.finishReview()
	if j.cancel != nil {
		j.cancel()
	}
}

func active(state string) bool {
	return state == Queued || state == Running || state == Verifying || state == Waiting
}

func terminal(state string) bool { return state == Completed || state == Canceled }

func (m *Manager) Action(id, action, value string, batch bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return os.ErrClosed
	}
	var selected *job
	for _, j := range m.jobs {
		if j.ID == id {
			selected = j
			break
		}
	}
	if selected == nil {
		return os.ErrNotExist
	}
	if action == "overwrite" && selected.Upload {
		return m.approveUpload(selected, value, batch)
	}
	if action == "cancel-clean" {
		if batch || !selected.canClean() || m.blocked[selected.Target.ID] {
			return errors.New("cleanup unavailable, keep temporary files instead")
		}
		selected.discard = true
		selected.revokeUpload()
		selected.State, selected.Reason, selected.Speed = Canceled, CancelChecking, 0
		m.changed()
		return nil
	}
	if !selected.validPaths() && action != "cancel" && action != "skip" && action != "pause" {
		return errors.New("请选择本机路径 / Choose a local path")
	}
	if action == "rename" && !Paths(selected.Upload).ValidName(value) {
		return errors.New("invalid new filename")
	}
	if action == "rename" {
		if selected.Published {
			return errors.New("already published, retry cleanup or cancel")
		}
		if selected.LinkCommit {
			return errLinkUnconfirmed
		}
		dest := selected.renamed(value)
		if selected.ExpectedDigest != "" && (selected.EditOriginal == "" || selected.EditOriginal == dest) {
			return errors.New("请从编辑副本另存为其他名称 / Save the edited copy under a different name")
		}
		key := Paths(selected.Upload).Key
		if key(dest) == key(selected.Temp) || key(dest) == key(selected.Destination) || selected.Upload && selected.Temp != "" && dest == path.Dir(selected.Temp) {
			return errors.New("choose a different destination outside the staging directory")
		}
		for _, child := range m.jobs {
			if selected.Upload && child.reservesUpload(selected.Batch) && child.Target.ID == selected.Target.ID && child.Destination == dest {
				return errors.New("已有上传使用此目标，请选择其他名称 / Destination reserved by another upload, choose another name")
			}
			if child.Parent == id {
				return errors.New("cannot rename a directory with queued children, cancel and select a new destination")
			}
		}
	}
	applyConflicts := batch && selected.State == Conflict && (action == "skip" || action == "overwrite")
	group := map[string]bool{id: true}
	changed := false
	for _, j := range m.jobs {
		if !(group[j.ID] || group[j.Parent] || batch && j.Batch == selected.Batch) {
			continue
		}
		group[j.ID] = true
		if terminal(j.State) || j.Committing && j.cancel != nil {
			continue
		}
		// Preserve unresolved rename evidence and legacy pin probes.
		if j.Upload && j.Committing && (j.Replace || j.Replacement != nil) {
			switch action {
			case "resume", "retry", "pause":
			case "cancel":
				if j.Replace || j.Replacement.Attempted {
					continue
				}
			default:
				continue
			}
		}
		if action == "overwrite" && (j.Upload || j.Directory || j.NameConflict) {
			continue
		}
		if applyConflicts && !j.mismatch && !m.blocked[j.Target.ID] {
			j.Policy = action
		}
		switch action {
		case "pause":
			if !active(j.State) && !(j.Scanned && j.State == Failed) {
				continue
			}
			j.PausedBy = id
			j.stop(Paused, "manually paused")
		case "cancel", "skip":
			if action == "skip" && j.State != Conflict {
				continue
			}
			j.revokeUpload()
			j.stop(Canceled, action+" (partial file retained if present)")
		case "resume", "retry":
			if m.blocked[j.Target.ID] || j.mismatch || fingerprint(j.Target) != j.Route || (j.State != Failed && j.State != Paused && j.State != Disconnected) {
				continue
			}
			if j != selected && j.State == Paused && (j.Reason == MissingLocal || !batch && j.PausedBy != id) {
				continue
			}
			j.State, j.failures, j.PausedBy = Queued, 0, ""
		case "overwrite", "rename":
			if m.blocked[j.Target.ID] || j.mismatch || fingerprint(j.Target) != j.Route {
				continue
			}
			if j.State != Conflict && !(action == "rename" && j.State == Failed && !j.Directory) {
				continue
			}
			// One literal basename must not collapse a batch of distinct files
			// onto the same destination.
			if action == "rename" && j != selected {
				continue
			}
			j.Replace = action == "overwrite"
			j.Policy = ""
			if !j.Replace {
				j.clearReview()
				j.ReviewRequired = j.Upload
				j.approved = nil
				dest := j.renamed(value)

				if j.State == Failed {
					j.Temp, j.Digest, j.Offset, j.Committing = "", "", 0, false
					j.Nonce, j.Witness, j.Sealed, j.RenameStage = "", "", false, false
				}
				j.Existing = nil
				j.Destination = dest
				j.NameConflict = false
				j.RecheckUpload = false
				j.Policy = ""
			}
			j.State = Queued
		default:
			return errors.New("unknown transfer action")
		}
		changed = true
	}
	if !changed {
		return errors.New("action unavailable, reconnect the matching profile or check the task state")
	}
	m.schedule()
	return nil
}

func (m *Manager) Disconnect(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	defer m.changed()
	m.blocked[id] = true
	for _, j := range m.jobs {
		if j.Target.ID == id {
			j.revokeUpload()
		}
		if j.Target.ID == id && j.discard {
			j.cancel()
		}
		if j.Target.ID == id && active(j.State) {
			j.stop(Disconnected, "host disconnected")
		}
	}
}

// Remembered versions can keep their existing jobs during a live login.
// Never authorize an unmatched manifest or rewrite the job's route hash.
func (m *Manager) Reconnect(t remote.Target, remembered ...remote.Target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	delete(m.blocked, t.ID)
	route := fingerprint(t)
	for _, j := range m.jobs {
		if j.Target.ID != t.ID || terminal(j.State) && !j.discard {
			continue
		}
		j.mismatch = j.Route != route && !j.rememberedRoute(t, remembered)
		if j.mismatch {
			j.revokeUpload()
			if j.discard {
				j.cancel()
			}
			if active(j.State) {
				j.stop(Disconnected, "profile changed")
			}
			continue
		}
		if j.Route == route {
			j.Target = t
		}
		if j.State == Disconnected || j.State == Waiting && j.retry != nil || j.State == Conflict && j.RecheckUpload {
			j.stop(Queued, j.Reason)
			j.failures = 0
		}
	}
	m.schedule()
}

func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	if !m.closing {
		m.closing = true
		for _, j := range m.jobs {
			j.revokeUpload()
			if j.discard {
				j.cancel()
			}
			if active(j.State) {
				j.stop(Disconnected, "application closed")
			}
		}
		m.schedule()
	}
	m.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.done:
		return m.closeErr
	}
}

func (m *Manager) schedule() {
	m.cancelSkippedRescans()
	m.settleDirectories()
	m.changed()
	type destination struct{ host, name string }
	occupied := make(map[destination]bool)
	key := func(j *job) destination {
		host := ""
		if j.Upload {
			host = j.Target.ID
		}
		return destination{host, Paths(j.Upload).Key(j.Destination)}
	}
	var busy int
	hosts := make(map[string]int)
	for _, j := range m.jobs {
		if j.cancel != nil {
			busy++
			occupied[key(j)] = true
			hosts[j.Target.ID]++
		}
	}
	if m.closing {
		if busy == 0 {
			close(m.drained)
		}
		return
	}
	// Relocated descendants must wait until their new parent exists.
	rescanning := make(map[string]bool)
	for _, j := range m.jobs {
		if j.RescanLocal {
			rescanning[j.ID] = true
		}
		if rescanning[j.Parent] {
			continue
		}
		if busy >= m.global {
			return
		}
		if j.State != Queued || !j.validPaths() || j.mismatch || j.Scanned || occupied[key(j)] || j.cancel != nil || hosts[j.Target.ID] >= m.perHost || m.blocked[j.Target.ID] {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		j.cancel = cancel
		j.PromptUpload = false
		j.createdHere = false
		j.State, j.Reason = Waiting, ""
		j.VerifiedOffset, j.FirstWriteOffset = -1, -1
		occupied[key(j)] = true
		busy++
		hosts[j.Target.ID]++
		go m.run(ctx, j, j.record)
	}
}

var errConflict = errors.New("destination exists")

func (m *Manager) run(ctx context.Context, j *job, r record) {
	// A reconnect can refresh a saved conflict and clear RecheckUpload.
	// Remember the purpose of this attempt before its metadata changes.
	refreshOnly := r.RecheckUpload
	var last time.Time
	publish := func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if j.discard {
			return errDiscard
		}
		if j.State != r.State || j.Offset == 0 && r.Offset > 0 || time.Since(last) > time.Second {
			last = time.Now()
			m.changed()
		}
		r.Policy = j.Policy
		j.record = r
		return nil
	}
	err := m.execute(ctx, &r, publish)
	if err == nil && !r.Upload && !r.Directory {
		r.rememberDownload()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Published {
		// A concurrent host disconnect may have canceled publish(). Keep
		// the stopped state but never forget the acknowledged publication.
		j.Published, j.Committing, j.Sealed = true, true, true
	}
	if j.discard {
		j.discard = false
		j.Reason = CancelIncomplete
		if errors.Is(err, errDiscarded) {
			j.Reason = errDiscarded.Error()
		}
	} else if ctx.Err() == nil || err == nil && !r.Directory {
		r.Policy = j.Policy
		j.record = r
		switch {
		case err == nil:
			j.State, j.Reason = Completed, ""
			if r.Directory {
				j.Scanned, j.State, j.RescanLocal = true, Running, false
			}
		case errors.Is(err, errMissingLocal):
			j.State, j.Reason, j.PausedBy = Paused, err.Error(), j.ID
		case errors.Is(err, errConflict):
			j.State, j.Reason = Conflict, err.Error()
			if j.Policy == "skip" && j.Replacement == nil {
				j.stop(Canceled, "skipped conflict, partial file retained")
			}
			if !j.Upload && j.Policy == "overwrite" && err == errConflict && !j.Replace {
				j.State, j.Replace, j.Policy = Queued, true, ""
			}
			j.tryBatchUpload()
			j.PromptUpload = !refreshOnly && j.State == Conflict && j.needsUploadPrompt()
		case errors.Is(err, errUploadIdentity):
			for _, other := range m.jobs {
				if other.Route == j.Route {
					other.revokeUpload()
				}
			}
			j.State, j.Reason = Failed, err.Error()
		case networkError(err):
			j.State, j.Reason = Disconnected, "connection lost, reconnect to resume"
			if j.failures < 3 {
				m.retryLater(j)
			}
		default:
			j.State, j.Reason = Failed, err.Error()
		}
	}
	j.Speed = 0
	j.Phase = ""
	if j.State != Queued && j.State != Paused {
		j.approved = nil
	}
	if terminal(j.State) {
		j.batchGrant = nil
	}
	j.finishReview()
	j.cancel()
	j.cancel = nil
	m.schedule()
}

func (m *Manager) retryLater(j *job) {
	delay := (500 * time.Millisecond) << j.failures
	j.failures++
	j.State, j.Reason = Waiting, "connection lost, retrying"
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if j.retry != timer || m.closing {
			return
		}
		j.retry = nil
		j.State = Queued
		m.schedule()
	})
	j.retry = timer
}

func networkError(err error) bool {
	var status *sftp.StatusError
	if errors.As(err, &status) {
		return status.FxCode() == sftp.ErrSSHFxNoConnection || status.FxCode() == sftp.ErrSSHFxConnectionLost
	}
	var op *net.OpError
	return errors.As(err, &op) || errors.Is(err, net.ErrClosed) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, connectionReset) ||
		errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, sftp.ErrSSHFxNoConnection)
}

func (m *Manager) execute(ctx context.Context, r *record, publish func() error) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !r.validPaths() {
		return errors.New("choose a local path for this platform")
	}
	if r.NameConflict {
		return errNameConflict
	}
	l, err := m.acquire(ctx, r.Target)
	if err != nil {
		if networkError(err) {
			return err
		}
		return errors.New("file connection failed, check authentication and host trust")
	}
	// A lease can signal loss before the next SFTP operation, e.g. while
	// waiting for the bandwidth budget. Never close a shared client directly.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if l.Done != nil {
		go func() {
			select {
			case <-l.Done:
				cancel(net.ErrClosed)
			case <-ctx.Done():
			}
		}()
		defer func() {
			if errors.Is(result, context.Canceled) && errors.Is(context.Cause(ctx), net.ErrClosed) {
				result = net.ErrClosed
			}
		}()
	}
	if l.Release != nil {
		release := sync.OnceFunc(l.Release)
		stop := context.AfterFunc(ctx, release)
		defer func() { stop(); release() }()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.Client == nil || l.HostKey == "" || r.Target.Jump.ID != "" && l.JumpKey == "" ||
		r.HostKey != "" && r.HostKey != l.HostKey || (r.HostKey != "" || r.JumpKey != "") && r.JumpKey != l.JumpKey {
		return errUploadIdentity
	}
	r.HostKey, r.JumpKey = l.HostKey, l.JumpKey
	r.State, r.Phase, r.UploadUnavailable, r.CanOverwrite = Verifying, CheckPrefix, false, false
	if r.Committing {
		r.Phase = CheckRecovery
	}
	if err := publish(); err != nil {
		return err
	}
	src, dst := filesystem{}, filesystem{l.Client}
	if !r.Upload {
		src, dst = dst, src
	}

	if err := dst.checkParents(r.Destination); err != nil {
		return err
	}
	if !r.Upload && !r.Committing && destinationBase(r.Destination) != filepath.Base(r.Destination) {
		r.NameConflict = true
		return errors.Join(errConflict, errors.New("文件名大小写冲突，请改名或跳过 / Name differs only by case, rename or skip"))
	}
	if r.RecheckLocal {
		if done, err := checkRelocated(ctx, r, src, dst); done || err != nil {
			return err
		}
	}
	if r.Committing {
		done, err := dst.recoverCommit(ctx, r, m.publicationBarrier(ctx, publish))
		if err != nil || done {
			return err
		}
	}
	if err := src.checkParents(r.Source); err != nil {
		return err
	}
	info, err := src.stat(r.Source)
	if err != nil {
		return err
	}
	if info.IsDir() != r.SourceDir {
		return errors.New("source type changed, select it again")
	}
	if info.IsDir() && r.Temp == "" {
		r.Directory = true
		r.Modified = info.ModTime()
		if err := publish(); err != nil {
			return err
		}
		return m.scan(ctx, r, src, dst)
	}
	if r.Directory {
		return errors.New("source directory changed")
	}
	if r.RecheckUpload {
		return r.refreshUpload(dst, info)
	}
	if r.reviewing || r.approved != nil {
		if err := r.prepareOverwrite(ctx, src, dst, info, publish); err != nil {
			return err
		}
	}
	if r.Sealed {
		if err := r.checkSource(info); err != nil {
			return err
		}
		return m.finish(ctx, r, src, dst, publish, info)
	}
	return m.copyFile(ctx, r, src, dst, info, publish)
}
