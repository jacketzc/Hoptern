package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/storage"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

type app struct {
	updates                          updateState
	terminalEnter                    enterKeys
	desktop                          desktopState
	sidebarWidth, fileSplit          *ui.Signal[float32]
	islands                          *ui.Signal[bool]
	revealProfileID                  string
	saveErr                          error
	edits                            *editManager
	runs                             map[string]*mappingRun
	temporaryRules                   []profile.Mapping
	mappingRev                       *ui.Signal[int]
	fileRoutes                       map[string]remote.Target
	loginRoutes                      map[remote.Target]remote.Target
	filePool                         *remote.FilePool
	sshConfigs                       []profile.Profile
	sshConfigHops                    []profile.Profile
	sshConfigMappings                []profile.Mapping
	sshConfigRevision                uint64
	sshConfigApproved                map[string]remote.Target
	sshConfigFolded                  bool
	recentExpanded                   *ui.Signal[bool]
	queue                            *transfer.Manager
	fileRev, pendingTransfers        *ui.Signal[int]
	stopQueueUI                      context.CancelFunc
	uploadReviews                    int
	readyReviews                     []uploadReview
	fileErr                          error
	shutdownDone                     chan struct{}
	shutdownErr                      error
	writing                          bool
	testing                          *probeRequest
	search                           ui.Element
	dir, dataDir                     string
	data                             profile.Data
	saves                            chan writeRequest
	restore                          restoreJournal
	startupSnapshot                  *profile.Data
	jobs                             sync.WaitGroup
	ssh                              *remote.Manager
	c                                *ui.Context
	w                                *mygo.Window
	closing                          bool
	tabs                             []*tab
	canvas                           ui.Element
	current                          *ui.Signal[*tab]
	revision, treeRev                *ui.Signal[int]
	selectedRow                      *ui.Signal[treeRow]
	activeRow                        *ui.Memo[treeRow]
	theme                            *ui.Signal[*ui.Theme]
	language, selected, query, quick *ui.Signal[string]
	notice                           *ui.Signal[message]
	warnings                         *ui.Signal[[]warning]
	openMenus                        int
	sidebar, modal                   *ui.Signal[bool]
	dialogs                          []*dialog
	tabbyDropBatch                   uint64
	marked                           map[string]bool
}

func (a *app) storageDir() string {
	if a.dataDir != "" {
		return a.dataDir
	}
	return a.dir
}

func newApp(dir, dataDir string, data profile.Data) *app {
	return &app{
		dir: dir, dataDir: dataDir, data: data, ssh: remote.New(dir),
		saves: make(chan writeRequest, 1), marked: map[string]bool{},
		sshConfigFolded: true,
	}
}

func loadLibrary() error {
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	path := filepath.Join(filepath.Dir(exe), nativeLibrary)
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != nativeDigest {
		return fmt.Errorf("invalid %s", nativeLibrary)
	}
	if e = os.Setenv("MYGO_GHOSTTY_VT", path); e != nil {
		return e
	}
	return terminal.Load()
}

func main() {
	if e := run(); e != nil {
		startupError(e)
		os.Exit(1)
	}
}

func run() error {
	if e := loadLibrary(); e != nil {
		return e
	}
	dir, dataDir, cache, e := storage.Directories()
	if e != nil {
		return e
	}
	data, lock, e := profile.Load(dir)
	if e != nil {
		return fmt.Errorf("cannot open profiles (already running or invalid configuration): %w", e)
	}
	defer lock.Close()
	dataLock, err := profile.PrepareData(dir, dataDir)
	if err != nil {
		return fmt.Errorf("cannot prepare application data: %w", err)
	}
	if dataLock != nil {
		defer dataLock.Close()
	}
	if err = os.MkdirAll(cache, 0700); err != nil {
		return err
	}
	if data.Settings.Language == "" {
		data.Settings.Language = "en"
		if strings.HasPrefix(os.Getenv("LANG"), "zh") {
			data.Settings.Language = "zh"
		}
	}
	a := newApp(dir, dataDir, data)
	a.updates.cache = cache
	if err := a.restore.resume(dir, &a.data); err != nil {
		return fmt.Errorf("cannot read restore journal: %w", err)
	}
	data = a.data
	a.startupSnapshot = &data
	_ = a.loadSSHConfig()
	if err := a.initFiles(); err != nil {
		return fmt.Errorf("cannot load transfers: %w", err)
	}
	_ = a.logLifecycle(true)
	defer func() { _ = a.logLifecycle(false) }()
	mygo.App.SetWindowStateStore(a)
	mygo.App.WhenReady(func() {
		a.w = mygo.NewWindow(mygo.WindowOptions{StateKey: "main", Title: "Hoptern", Width: 1280, Height: 800, MinWidth: 800, MinHeight: 520, Content: ui.View(a.mount)})
		a.watchNativeEnter()
		a.w.OnClose(func(e *mygo.CloseEvent) {
			e.PreventDefault()
			a.closeWindow()
		})
		if a.c != nil {
			a.syncTray()
		}
		a.w.OnClosed(func() { mygo.App.Quit() })
	})
	e = mygo.App.Run()
	a.shutdown()
	<-a.shutdownDone
	if a.shutdownErr != nil {
		return a.shutdownErr
	}
	return e
}

func (a *app) shutdown() {
	if a.closing {
		return
	}
	if a.sidebarWidth != nil && a.data.Settings.RestoreWindow && !a.writing {
		a.data.Layout = profile.Layout{SidebarHidden: !a.sidebar.Peek(), SidebarWidth: a.sidebarWidth.Peek(), FileSplit: a.fileSplit.Peek()}
		a.save()
	}
	a.closing = true
	if a.updates.stop != nil {
		a.updates.stop()
	}
	a.stopTray()
	for id := range a.runs {
		a.stopMapping(id)
	}
	if a.testing != nil {
		a.testing.cancel()
	}
	for _, t := range a.tabs {
		a.dispose(t)
	}
	a.closeFiles()
	close(a.saves)
	a.jobs.Go(a.ssh.Close)
	a.shutdownDone = make(chan struct{})
	go func() {
		defer close(a.shutdownDone)
		drained := make(chan struct{})
		go func() { a.jobs.Wait(); close(drained) }()
		select {
		case <-drained:
			if a.saveErr != nil {
				a.shutdownErr = fmt.Errorf("settings: %w", a.saveErr)
			}
			if a.fileErr != nil {
				a.shutdownErr = fmt.Errorf("transfer shutdown: %w", a.fileErr)
			}
		case <-time.After(8 * time.Second):
			a.shutdownErr = fmt.Errorf("shutdown timed out, changes may not have been saved")
		}
	}()
}

func (a *app) quit() {
	if a.closing {
		return
	}
	a.shutdown()
	if a.w == nil {
		return
	}
	go func() {
		<-a.shutdownDone
		a.c.Post(func() {
			if a.shutdownErr == nil {
				a.w.Destroy()
				return
			}
			// No operations are accepted after shutdown. Keep a save failure
			// visible until acknowledged, including launches without a terminal.
			a.show(&dialog{cancel: func() { a.w.Destroy() }, build: func() {
				ui.Text(a.tr("清理未完成，部分改动可能未保存。", "Shutdown incomplete. Some changes may be unsaved."))
				ui.Text(a.shutdownErr.Error())
				ui.Button(a.tr("退出", "Quit")).OnClick(func() { a.w.Destroy() })
			}})
		})
	}()
}

func (a *app) post(fn func()) {
	a.c.Post(func() {
		if !a.closing {
			fn()
		}
	})
}

func bump(v *ui.Signal[int]) { v.Set(v.Peek() + 1) }

func (a *app) tr(zh, en string) string {
	if a.language.Peek() == "zh" {
		return zh
	}
	return en
}
