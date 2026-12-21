package transfer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jacketzc/Hoptern/internal/remote"
)

type record struct {
	Task
	Temp, Digest string
	Replace      bool
}

type job struct {
	record
	cancel context.CancelFunc
}

// Manager owns all mutable queue state. Workers operate on private copies,
// publishing checkpoints under mu. No filesystem or lease calls hold mu.
type Manager struct {
	mu      sync.Mutex
	acquire Acquire
	jobs    []*job
	blocked map[string]bool
	closing bool
	done    chan struct{}
	limit   int64
	next    time.Time
}

func New(dir string, acquire Acquire) (*Manager, error) {
	if acquire == nil {
		return nil, errors.New("missing file connection provider")
	}
	return &Manager{acquire: acquire, blocked: make(map[string]bool), done: make(chan struct{})}, nil
}

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validPath(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p && p != "/" && !strings.ContainsRune(p, 0) && utf8.ValidString(p)
}
func basename(p string) bool {
	return p != "" && p != "." && p != ".." && !strings.ContainsAny(p, "/\x00") && utf8.ValidString(p)
}

func (m *Manager) Enqueue(requests []Request) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return os.ErrClosed
	}
	for _, r := range requests {
		if r.Target.ID == "" || !validPath(r.Source) || !validPath(r.Destination) {
			return errors.New("invalid transfer target or absolute path")
		}
		if m.blocked[r.Target.ID] {
			return errors.New("reconnect before transferring")
		}
	}
	batch := newID()
	for _, r := range requests {
		m.jobs = append(m.jobs, &job{record: record{Task: Task{Request: r, ID: newID(), Batch: batch, State: Queued}}})
	}
	m.schedule()
	return nil
}

func (m *Manager) Snapshot() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Task, len(m.jobs))
	for i, j := range m.jobs {
		out[i] = j.Task
	}
	return out
}

func (m *Manager) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	keep := m.jobs[:0]
	for _, j := range m.jobs {
		if j.State != Completed && j.State != Canceled || j.cancel != nil {
			keep = append(keep, j)
		}
	}
	clear(m.jobs[len(keep):])
	m.jobs = keep
}

func (m *Manager) SetLimit(n int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.limit = max(0, n)
	m.next = time.Time{}
}
func (m *Manager) Limit() int64 { m.mu.Lock(); defer m.mu.Unlock(); return m.limit }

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
	j.State, j.Reason, j.Speed = state, why, 0
	if j.cancel != nil {
		j.cancel()
	}
}
func active(state string) bool {
	return state == Queued || state == Running || state == Verifying || state == Waiting
}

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
	if action == "rename" && !basename(value) {
		return errors.New("invalid new filename")
	}
	changed := false
	for _, j := range m.jobs {
		if j != selected && (!batch || j.Batch != selected.Batch) {
			continue
		}
		if j.State == Completed || j.State == Canceled {
			continue
		}
		switch action {
		case "pause":
			if !active(j.State) {
				continue
			}
			j.stop(Paused, "manually paused")
		case "cancel", "skip":
			if action == "skip" && j.State != Conflict {
				continue
			}
			j.stop(Canceled, action+" (partial file retained if present)")
		case "resume", "retry":
			if m.blocked[j.Target.ID] || (j.State != Failed && j.State != Paused && j.State != Disconnected) {
				continue
			}
			j.State = Queued
		case "overwrite", "rename":
			if j.State != Conflict || m.blocked[j.Target.ID] {
				continue
			}
			j.Replace = action == "overwrite"
			if !j.Replace {
				j.Destination = path.Join(path.Dir(j.Destination), value)
			}
			j.State = Queued
		default:
			return errors.New("unknown transfer action")
		}
		changed = true
	}
	if !changed {
		return errors.New("action unavailable in current transfer state")
	}
	m.schedule()
	return nil
}

func (m *Manager) Disconnect(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.blocked[id] = true
	for _, j := range m.jobs {
		if j.Target.ID == id && active(j.State) {
			j.stop(Disconnected, "host disconnected")
		}
	}
}
func (m *Manager) Reconnect(t remote.Target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	delete(m.blocked, t.ID)
	for _, j := range m.jobs {
		if j.Target == t && j.State == Disconnected {
			j.State = Queued
		}
	}
	m.schedule()
}

func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	if !m.closing {
		m.closing = true
		for _, j := range m.jobs {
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
		return nil
	}
}

func (m *Manager) schedule() {
	var busy int
	hosts := make(map[string]int)
	for _, j := range m.jobs {
		if j.cancel != nil {
			busy++
			hosts[j.Target.ID]++
		}
	}
	if m.closing {
		if busy == 0 {
			close(m.done)
		}
		return
	}
	for _, j := range m.jobs {
		if busy >= 4 {
			return
		}
		if j.State != Queued || j.cancel != nil || hosts[j.Target.ID] >= 2 || m.blocked[j.Target.ID] {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		j.cancel = cancel
		j.State = Waiting
		busy++
		hosts[j.Target.ID]++
		go m.run(ctx, j, j.record)
	}
}

var errConflict = errors.New("destination exists")

func (m *Manager) run(ctx context.Context, j *job, r record) {
	publish := func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		j.record = r
		return nil
	}
	err := m.execute(ctx, &r, publish)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil || ctx.Err() == nil {
		j.record = r
		switch {
		case err == nil:
			j.State, j.Reason = Completed, ""
		case errors.Is(err, errConflict):
			j.State, j.Reason = Conflict, err.Error()
		default:
			j.State, j.Reason = Failed, err.Error()
		}
	}
	j.Speed = 0
	j.cancel()
	j.cancel = nil
	m.schedule()
}

func (m *Manager) execute(ctx context.Context, r *record, publish func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l, err := m.acquire(ctx, r.Target)
	if err != nil {
		return err
	}
	if l.Release != nil {
		release := sync.OnceFunc(l.Release)
		stop := context.AfterFunc(ctx, release)
		defer func() { stop(); release() }()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.Client == nil || l.HostKey == "" || (r.HostKey != "" && (r.HostKey != l.HostKey || r.JumpKey != l.JumpKey)) {
		return errors.New("file connection identity mismatch")
	}
	r.HostKey, r.JumpKey = l.HostKey, l.JumpKey
	r.State = Verifying
	if err := publish(); err != nil {
		return err
	}
	src, dst := filesystem{}, filesystem{l.Client}
	if !r.Upload {
		src, dst = dst, src
	}
	return m.copyFile(ctx, r, src, dst, publish)
}
