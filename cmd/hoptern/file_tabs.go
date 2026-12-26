package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func (a *app) initFiles() error {
	if err := a.initEdits(); err != nil {
		return err
	}
	a.filePool = remote.NewFilePool(a.dir)
	var err error
	a.queue, err = transfer.New(a.storageDir(), a.acquireFiles)
	if err == nil {
		if a.data.LegacyRate {
			a.data.Settings.RateLimit = a.queue.Limit()
			a.data.LegacyRate = false
		}
		a.applyTransferSettings()
		a.fileRoutes = a.savedRoutes()
		a.queue.RestoreTargets(a.fileRoutes)
		a.recoverEditTasks(a.queue.Snapshot())
	}
	return err
}

func (a *app) applyTransferSettings() {
	if a.queue == nil {
		return
	}
	p := a.data.Settings
	if a.queue.Limit() != p.RateLimit {
		a.queue.SetLimit(p.RateLimit)
	}
	a.queue.SetConcurrency(p.GlobalTransfers, p.HostTransfers)
}

func (a *app) savedRoutes() map[string]remote.Target {
	routes := make(map[string]remote.Target, len(a.data.Profiles)+len(a.sshConfigs))
	for _, p := range a.data.Profiles {
		routes[p.ID] = a.destination(p)
	}
	for _, p := range a.sshConfigs {
		routes[p.ID] = a.destination(p)
	}
	return routes
}

// A profile edit may also change an inherited algorithm or a jump route.
func (a *app) refreshFileRoutes() {
	if a.queue == nil && len(a.loginRoutes) == 0 {
		return
	}
	next := a.savedRoutes()
	for old, current := range a.loginRoutes {
		if next[old.ID] != current {
			delete(a.loginRoutes, old)
		}
	}
	for id, prev := range a.fileRoutes {
		if next[id] != a.liveRoute(prev) {
			a.stopFiles(id)
		}
	}
	a.fileRoutes = next
}

func (a *app) watchQueue() {
	a.fileRev = ui.NewSignal(0)
	if a.pendingTransfers == nil {
		a.pendingTransfers = ui.NewSignal(0)
	}
	if a.queue == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.stopQueueUI = cancel
	last := a.queue.Snapshot()
	a.pendingTransfers.Set(countPendingTasks(last, ""))
	a.jobs.Go(func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				next := a.queue.Snapshot()
				previous := last
				changed := !slices.Equal(next, last)
				last = next
				a.post(func() {
					if changed {
						a.pendingTransfers.Set(countPendingTasks(next, ""))
						a.notifyTransfers(previous, next)
						bump(a.fileRev)
					}
					a.pollEdits(next)
					a.promptUploadConflict(next)
					if t := a.current.Peek(); t != nil && t.files != nil {
						a.refreshTaskSnapshot(t, next)
					}
				})
			}
		}
	})
}

func (a *app) currentRoute(t remote.Target) bool {
	p, ok := a.saved(t.ID)
	return ok && a.liveRoute(t) == a.destination(p)
}

// Resolve profiles only on the UI thread. Even a restored task must use the
// current credential binding and pass the original route comparison.
func (a *app) acquireFiles(ctx context.Context, target remote.Target) (transfer.Lease, error) {
	type access struct {
		target  remote.Target
		prompts remote.Prompts
	}
	reply := make(chan access, 1)
	a.post(func() {
		defer close(reply)
		if ctx.Err() != nil || !a.currentRoute(target) {
			return
		}
		p, _ := a.saved(target.ID)
		reply <- access{a.liveRoute(target), a.prompts(a.data, p, "")}
	})
	select {
	case <-ctx.Done():
		return transfer.Lease{}, ctx.Err()
	case auth, ok := <-reply:
		if !ok {
			return transfer.Lease{}, errors.New("profile or connection settings changed")
		}
		session, err := a.filePool.Open(ctx, auth.target, auth.prompts)
		return transfer.Lease(session), err
	}
}

func (a *app) openFiles(p profile.Profile) { a.openFilesAt(p, "") }

func (a *app) openFilesAt(p profile.Profile, dir string) *tab {
	if a.closing || a.needsSetup(p) || a.queue == nil {
		return nil
	}
	target := a.liveRoute(a.destination(p))
	if !a.currentRoute(target) {
		a.notice.Set(failure(a.tr("档案已变更，请从连接树重新打开", "Profile changed. Open from Connections.")))
		return nil
	}
	for _, t := range a.tabs {
		if t.files != nil && a.sameLiveRoute(t.actual, target) {
			a.current.Set(t)
			if t.failed.Peek() {
				t.files.requestedDir = dir
				a.reconnectFiles(t)
			} else if dir != "" {
				if t.files.online && t.files.remote.loaded {
					a.readPreferredFiles(t, t.files.remote, dir, t.files.remote.dir)
				} else {
					t.files.requestedDir = dir
				}
			}
			return t
		}
	}
	t, _ := a.newTab(p, nil)
	t.actual = target
	t.label = "SFTP · " + p.Name
	t.ordinal = 1
	t.queueView = &queueView{}
	t.files = a.newFilePage(t)
	t.files.requestedDir = dir
	a.reconnectFiles(t)
	return t
}

func (a *app) reconnectFiles(t *tab) {
	if a.closing {
		return
	}
	if !slices.Contains(a.tabs, t) || !a.currentRoute(t.actual) {
		a.notice.Set(failure(a.tr("档案已变更，请从连接树重新打开", "Profile changed. Open from Connections.")))
		return
	}
	a.filePool.Allow(t.actual.ID)
	a.reconnectTransfers(t.actual)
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
	a.enqueueTyped(t, upload, sources, destDir, nil)
}
func (a *app) enqueueTyped(t *tab, upload bool, sources []string, destDir string, dirs map[string]bool) bool {
	if !slices.Contains(a.tabs, t) || !t.files.online || !a.currentRoute(t.actual) || !filePaths(upload).IsAbs(destDir) {
		a.notice.Set(failure(a.tr("请检查连接和目标目录", "Check the connection and destination folder")))
		return false
	}
	lease := t.files.lease
	batch := make([]transfer.Request, 0, len(sources))
	for _, source := range sources {
		name := filePaths(!upload).Base(source)
		request := transfer.Request{Target: a.liveRoute(t.actual), Source: source, SourceDir: dirs[source], Upload: upload, HostKey: lease.HostKey, JumpKey: lease.JumpKey}
		request.SetDestination(destDir, name)
		batch = append(batch, request)
	}
	return a.enqueueBatch(t, batch)
}

func (a *app) enqueueBatch(t *tab, batch []transfer.Request) bool {
	if !a.fileLeaseOpen(t.files) {
		return false
	}
	if err := a.queue.Enqueue(batch); err != nil {
		a.notice.Set(failure(err.Error()))
		return false
	}
	t.files.trackTransfers(a.queue.Snapshot())
	bump(a.fileRev)
	a.notice.Set(message{text: fmt.Sprintf(a.tr("已加入队列 · %d", "Queued · %d"), len(batch)) + " · " + fileText(a.queueHost(t.actual))})
	return true
}

func (a *app) authorizeTask(task transfer.Task) error {
	if a.closing {
		return context.Canceled
	}
	p, ok := a.saved(task.Target.ID)
	current := a.destination(p)
	if !ok || !a.queue.Authorize(task.ID, current, a.previousRoutes(current)...) {
		return errors.New(a.tr("档案或身份已变更，无法恢复", "Profile or identity changed. Cannot resume."))
	}
	a.filePool.Allow(p.ID)
	return nil
}

func (a *app) resumeTask(id, action string, batch bool) error {
	job, ok := a.queueFind(id)
	if !ok {
		return errors.New(a.tr("任务已移除", "Task removed"))
	}
	if err := a.authorizeTask(job); err != nil {
		return err
	}
	return a.queue.Action(id, action, "", batch)
}

func (a *app) pendingTasks(id string) int {
	if a.queue == nil {
		return 0
	}
	return countPendingTasks(a.queue.Snapshot(), id)
}

func countPendingTasks(tasks []transfer.Task, id string) int {
	count := 0
	for _, j := range tasks {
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
	a.stopEdits(id)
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
	a.stopEdits("")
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
