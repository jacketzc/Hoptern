package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func (a *app) initFiles() error {
	a.filePool = remote.NewFilePool(a.dir)
	var err error
	a.queue, err = transfer.New(a.dir, a.acquireFiles)
	return err
}

func (a *app) watchQueue() {
	a.fileRev = ui.NewSignal(0)
	if a.queue == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.stopQueueUI = cancel
	a.jobs.Go(func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		var last []transfer.Task
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				next := a.queue.Snapshot()
				if !slices.Equal(next, last) {
					last = next
					a.post(func() { bump(a.fileRev) })
				}
			}
		}
	})
}

func (a *app) currentRoute(t remote.Target) bool {
	p, ok := a.saved(t.ID)
	return ok && t == destination(a.data, p)
}

// Resolve profiles only on the UI thread. Even a restored task must use the
// current credential binding and pass the original route comparison.
func (a *app) acquireFiles(ctx context.Context, target remote.Target) (transfer.Lease, error) {
	reply := make(chan remote.Prompts, 1)
	a.post(func() {
		defer close(reply)
		if ctx.Err() != nil || !a.currentRoute(target) {
			return
		}
		p, _ := a.saved(target.ID)
		reply <- a.prompts(a.data, p, "")
	})
	select {
	case <-ctx.Done():
		return transfer.Lease{}, ctx.Err()
	case prompts, ok := <-reply:
		if !ok {
			return transfer.Lease{}, errors.New("profile or connection settings changed")
		}
		session, err := a.filePool.Open(ctx, target, prompts)
		return transfer.Lease(session), err
	}
}

func (a *app) openFiles(p profile.Profile) {
	if a.closing || a.queue == nil {
		return
	}
	target := destination(a.data, p)
	if !a.currentRoute(target) {
		a.notice.Set(failure(a.tr("档案已变更，请从连接树重新打开", "Profile changed. Open from Connections.")))
		return
	}
	for _, t := range a.tabs {
		if t.files != nil && t.actual == target {
			a.current.Set(t)
			if t.failed.Peek() {
				a.reconnectFiles(t)
			}
			return
		}
	}
	t, _ := a.newTab(p, nil)
	t.actual = target
	t.label = "SFTP · " + p.Name
	t.ordinal = 1
	t.queueView = &queueView{}
	t.files = a.newFilePage(t)
	a.reconnectFiles(t)
}

func (a *app) reconnectFiles(t *tab) {
	if !slices.Contains(a.tabs, t) || !a.currentRoute(t.actual) {
		a.notice.Set(failure(a.tr("档案已变更，请从连接树重新打开", "Profile changed. Open from Connections.")))
		return
	}
	a.filePool.Allow(t.actual.ID)
	a.queue.Reconnect(t.actual)
	a.startBrowser(t)
}

func (a *app) openTransfers() {
	if a.closing || a.queue == nil {
		return
	}
	for _, t := range a.tabs {
		if t.globalQueue() {
			a.current.Set(t)
			return
		}
	}
	t, _ := a.newTab(profile.Profile{}, nil)
	t.queueView = &queueView{}
	t.label = a.tr("传输", "Transfers")
	t.state.Set(t.label)
	t.ordinal = 1
}

func (t *tab) globalQueue() bool { return t.queueView != nil && t.files == nil }

func (a *app) enqueueFiles(t *tab, upload bool, sources []string, destDir string) {
	if !slices.Contains(a.tabs, t) || !t.files.online || !a.currentRoute(t.actual) || !path.IsAbs(destDir) {
		a.notice.Set(failure(a.tr("请检查连接和目标目录", "Check the connection and destination folder")))
		return
	}
	lease := t.files.lease
	batch := make([]transfer.Request, 0, len(sources))
	for _, source := range sources {
		batch = append(batch, transfer.Request{Target: t.actual, Source: source, Destination: path.Join(destDir, path.Base(source)), Upload: upload, HostKey: lease.HostKey, JumpKey: lease.JumpKey})
	}
	if err := a.queue.Enqueue(batch); err != nil {
		a.notice.Set(failure(err.Error()))
	} else {
		bump(a.fileRev)
		a.notice.Set(message{text: fmt.Sprintf(a.tr("已加入队列 · %d", "Queued · %d"), len(batch))})
	}
}

func (a *app) resumeTask(id, action string, batch bool) error {
	for _, job := range a.queue.Snapshot() {
		if job.ID != id {
			continue
		}
		if !a.currentRoute(job.Target) {
			return errors.New(a.tr("档案或身份已变更", "Profile or identity changed"))
		}
		if job.State == transfer.Disconnected {
			a.filePool.Allow(job.Target.ID)
			a.queue.Reconnect(job.Target)
			return nil
		}
		return a.queue.Action(id, action, "", batch)
	}
	return errors.New(a.tr("任务已移除", "Task removed"))
}

func (a *app) pendingTasks(id string) int {
	if a.queue == nil {
		return 0
	}
	count := 0
	for _, j := range a.queue.Snapshot() {
		if (id == "" || j.Target.ID == id) && j.State != transfer.Completed && j.State != transfer.Canceled {
			count++
		}
	}
	return count
}

func (a *app) disconnect(id string) { a.confirmDisconnect(id, nil) }

func (a *app) stopFiles(id string) {
	if a.queue == nil {
		return
	}
	// Revoke dispatch and mark interruptions before a channel can return an I/O error.
	a.queue.Disconnect(id)
	cleanup := a.filePool.Block(id)
	for _, t := range a.tabs {
		if t.files != nil && t.actual.ID == id {
			a.stopBrowser(t)
		}
	}
	a.jobs.Go(cleanup)
}

func (a *app) closeFiles() {
	if a.queue == nil {
		return
	}
	if a.stopQueueUI != nil {
		a.stopQueueUI()
	}
	a.jobs.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		a.fileErr = a.queue.Close(ctx)
		a.filePool.Close()
	})
}
