package main

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

// Only the UI thread touches session state. Workers receive immutable values.
// The session belongs to the app, independent of any browser tab.
type editManager struct {
	root   string
	copies map[editIdentity]*editCopy
}

type editCopy struct {
	dir                       string
	record                    editRecord
	target                    remote.Target
	ctx                       context.Context
	cancel                    context.CancelFunc
	busy                      bool
	last                      os.FileInfo
	lastRead, stableSince     time.Time
	latest, offered           string
	autoName                  string
	taskID, sending, snapshot string
	warned                    bool
}

func (c *editCopy) activate(t remote.Target) {
	if c.ctx == nil {
		c.ctx, c.cancel = context.WithCancel(context.Background())
		c.target = t
		c.last, c.offered = nil, ""
	}
}

func (c *editCopy) stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.ctx, c.cancel, c.autoName = nil, nil, ""
	c.target = remote.Target{}
}

func (a *app) stopEdits(id string) {
	if a.edits == nil {
		return
	}
	for _, c := range a.edits.copies {
		if id == "" || c.target.ID == id {
			c.stop()
		}
	}
}

func (a *app) pendingEdits() int { return a.countPendingEdits(nil) }

func (a *app) countPendingEdits(fresh map[string]string) int {
	n := 0
	if a.edits != nil {
		for _, c := range a.edits.copies {
			digest := c.latest
			if fresh != nil {
				digest = fresh[c.record.filename(c.dir)]
			}
			if c.record.Uploaded != "" && (digest != c.record.Uploaded || c.taskID != "") {
				n++
			}
		}
	}
	return n
}

func (a *app) editError(c *editCopy, err error) {
	c.autoName = ""
	name := fileText(c.record.Remote)
	if c.target.Host != "" {
		name = fileText(a.queueHost(c.target)) + " · " + name
	}
	a.addWarning(warning{editDir: c.dir, text: a.tr("编辑副本已保留，打开编辑副本菜单重试", "Edit copy kept. Retry from Editing copies") + " · " + name + " · " + fileText(err.Error())})
}

// An observed digest must survive a quiet interval. The snapshot is hashed
// once more after approval, so a delayed dialog cannot authorize a newer save.
func (c *editCopy) observed(digest string, now time.Time) bool {
	if c.latest != digest {
		c.latest, c.stableSince = digest, now
		c.offered = ""
	}
	return c.ctx != nil && c.latest != c.record.Uploaded && c.latest != c.offered && now.Sub(c.stableSince) >= 750*time.Millisecond
}

func (a *app) pollEdits(tasks []transfer.Task) {
	if a.edits == nil || a.closing {
		return
	}
	for _, c := range a.edits.copies {
		if c.busy {
			continue
		}
		if c.taskID != "" {
			a.followEdit(c, tasks)
			continue
		}
		if c.ctx == nil && (c.latest != "" || c.warned) {
			continue
		}
		a.scanEdit(c)
	}
}

// A resumed queue item must finish or be canceled before another save can
// be sent. Never infer success merely because a task disappeared.
func (a *app) followEdit(c *editCopy, tasks []transfer.Task) {
	var task transfer.Task
	for _, candidate := range tasks {
		if candidate.ID == c.taskID {
			task = candidate
			break
		}
	}
	// A posted ticker snapshot can predate admission on the UI thread.
	if task.ID == "" {
		task, _ = a.queueFind(c.taskID)
	}
	if task.ID == "" {
		c.taskID = ""
		a.editError(c, errors.New(a.tr("无法确认上传结果", "Upload outcome unknown")))
		return
	}
	if task.ExpectedDigest != c.sending || task.Source != c.snapshot || !task.Upload || task.HostKey != c.record.HostKey || task.JumpKey != c.record.JumpKey || editHash(task.Target) != c.record.Route {
		c.stop()
		c.taskID = ""
		a.editError(c, errStaleEntry)
		return
	}
	switch task.State {
	case transfer.Completed, transfer.Canceled:
		completed := task.State == transfer.Completed
		snapshot, r, dir := c.snapshot, c.record, c.dir
		if completed {
			r.Uploaded = c.sending
		} else {
			c.autoName = ""
		}
		c.taskID, c.sending, c.snapshot = "", "", ""
		c.busy = true
		a.jobs.Go(func() {
			var err error
			if completed {
				err = r.save(dir)
			}
			// Never touch the editor's working file.
			if err == nil {
				err = os.Remove(snapshot)
			}
			a.post(func() {
				c.busy, c.warned, c.last = false, false, nil
				if err != nil {
					a.editError(c, err)
					return
				}
				c.record = r
				// Always resample, even if the editor was stopped mid-upload.
				if c.ctx == nil {
					c.latest = ""
				}
			})
		})
	case transfer.Failed, transfer.Conflict, transfer.Disconnected:
		if !c.warned {
			c.warned = true
			a.editError(c, errors.New(a.tr("请在传输队列处理或取消该任务", "Resolve or cancel the task in Transfers")))
		}
	}
}

func (a *app) scanEdit(c *editCopy) {
	c.busy = true
	name, last, digest := c.record.filename(c.dir), c.last, c.latest
	full := time.Since(c.lastRead) > 15*time.Second
	a.jobs.Go(func() {
		info, err := localEntryInfo(name)
		changed := err == nil && (full || last == nil || !sameFileEntry(fileEntry{last, name}, info, false))
		if changed {
			digest, err = readEdit(context.Background(), nil, name, io.Discard)
		}
		a.post(func() {
			c.busy = false
			if err != nil {
				if !c.warned {
					c.warned = true
					a.editError(c, err)
				}
				return
			}
			c.warned, c.last = false, info
			if changed {
				c.lastRead = time.Now()
			}
			if c.observed(digest, time.Now()) && !a.modal.Peek() && a.openMenus == 0 {
				a.checkEdit(c)
			}
		})
	})
}

// SFTP v3 does not offer compare-and-swap. Even if the byte digest still
// matches, only offer a fresh name. A changed or missing original revokes
// automation before any queue admission.
func checkEditOrigin(ctx context.Context, l transfer.Lease, r editRecord) (bool, error) {
	if l.HostKey != r.HostKey || l.JumpKey != r.JumpKey || l.Client == nil {
		return false, errStaleEntry
	}
	sum, err := readEdit(ctx, l.Client, r.Remote, io.Discard)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errStaleEntry) {
		return true, nil
	}
	if err != nil || sum != r.Original {
		return true, err
	}
	st, err := l.Client.Lstat(r.Remote)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	return st.Mode() != r.Mode || st.ModTime().UnixNano() != r.Modified, nil
}

func (a *app) checkEdit(c *editCopy) {
	c.busy, c.offered = true, c.latest
	ctx, target, r := c.ctx, c.target, c.record
	a.jobs.Go(func() {
		l, err := a.acquireFiles(ctx, target)
		var conflict bool
		if err == nil {
			defer l.Release()
			conflict, err = checkEditOrigin(ctx, l, r)
		}
		a.post(func() {
			c.busy = false
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				a.editError(c, err)
				return
			}
			if conflict {
				c.autoName = ""
			}
			if a.modal.Peek() || a.openMenus != 0 {
				c.offered = ""
				return
			}
			if c.autoName != "" {
				ext := path.Ext(c.autoName)
				name := strings.TrimSuffix(c.autoName, ext) + "-" + rand.Text()[:10] + ext
				a.sendEdit(c, name, false)
				return
			}
			a.confirmEdit(c, conflict)
		})
	})
}

func (a *app) sendEdit(c *editCopy, name string, recheck bool) {
	ctx, r, dir, digest, target := c.ctx, c.record, c.dir, c.offered, c.target
	if ctx == nil || c.taskID != "" || !filePaths(true).ValidName(name) || name == path.Base(r.Remote) {
		return
	}
	c.busy = true
	a.jobs.Go(func() {
		var conflict bool
		var err error
		var snapshot string
		if recheck {
			var lease transfer.Lease
			lease, err = a.acquireFiles(ctx, target)
			if err == nil {
				conflict, err = checkEditOrigin(ctx, lease, r)
				lease.Release()
			}
		}
		if err == nil && !conflict {
			snapshot, err = freezeEdit(ctx, dir, r, digest)
		}
		a.post(func() {
			c.busy = false
			if err == nil && (ctx.Err() != nil || !a.currentRoute(target)) {
				err = context.Canceled
			}
			if err == nil && conflict {
				c.autoName = ""
				if a.modal.Peek() || a.openMenus != 0 {
					c.offered = ""
					return
				}
				a.confirmEdit(c, true)
				return
			}
			if err == nil {
				request := transfer.Request{
					Target: target, Upload: true, ExpectedDigest: digest, EditOriginal: r.Remote,
					Source: snapshot, Destination: path.Join(path.Dir(r.Remote), name),
					HostKey: r.HostKey, JumpKey: r.JumpKey,
				}
				c.taskID, err = a.queue.EnqueueTracked(request)
			}
			if err != nil {
				if snapshot != "" {
					a.jobs.Go(func() { os.Remove(snapshot) })
				}
				c.last = nil
				if ctx.Err() == nil {
					a.editError(c, err)
				}
				return
			}
			c.snapshot, c.sending, c.warned = snapshot, digest, false
			bump(a.fileRev)
		})
	})
}

// The queue restores paused transfers after the copies have been loaded.
// Rebind by private snapshot and route, without reopening a session.
func (a *app) recoverEditTasks(tasks []transfer.Task) {
	for _, t := range tasks {
		if !t.Upload || t.State == transfer.Completed || t.State == transfer.Canceled {
			continue
		}
		base := filepath.Base(t.Source)
		if !strings.HasPrefix(base, "send-") || len(t.ExpectedDigest) != 64 {
			continue
		}
		for key, c := range a.edits.copies {
			if filepath.Dir(t.Source) == c.dir && editKey(t.Target, transfer.Lease{HostKey: t.HostKey, JumpKey: t.JumpKey}, key.Remote) == key {
				c.taskID, c.snapshot, c.sending = t.ID, t.Source, t.ExpectedDigest
				break
			}
		}
	}
}
