package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/jacketzc/Hoptern/internal/storage"
)

type filePlaces struct {
	Directory string
	Favorites []string
}

func (p *filePane) remember(dir string, step int) {
	if step != 0 && p.index+step >= 0 && p.index+step < len(p.history) && p.history[p.index+step] == dir {
		p.index += step
	} else if len(p.history) == 0 || p.history[p.index] != dir {
		if len(p.history) > 0 {
			p.history = p.history[:p.index+1]
		}
		p.history = append(p.history, dir)
		p.index = len(p.history) - 1
	}
	p.dir = dir
}

func (a *app) fileHistory(t *tab, p *filePane, step int) {
	if i := p.index + step; i >= 0 && i < len(p.history) {
		a.navigateFiles(t, p, p.history[i], step)
	}
}

// The UI orders reads and atomic writes, including across a quick close/reopen.
// Waiting for the previous snapshot and all disk access happen off the UI thread.
var lastPlacesJob <-chan struct{}

func (a *app) placesJob(work func()) {
	before := lastPlacesJob
	done := make(chan struct{})
	lastPlacesJob = done
	a.jobs.Go(func() {
		defer close(done)
		if before != nil {
			<-before
		}
		work()
	})
}

func (a *app) loadPlaces(t *tab, p *filePane) {
	f := t.files
	first := !p.loaded
	open := func(previous string) {
		p.loadingPlaces = false
		if u := f.upload.Peek(); u != nil {
			a.openUploadPane(t, p, u)
			return
		}
		preferred := ""
		if first {
			preferred = a.data.Settings.FileLocalDir
			if p.remote {
				preferred = a.data.Settings.FileRemoteDir
			}
			if !p.validPlace(preferred) {
				preferred = ""
			}
		}
		if p.remote {
			requested := f.requestedDir
			if requested == "" {
				requested = preferred
			}
			f.requestedDir = ""
			a.readPreferredFiles(t, p, requested, previous)
			return
		}
		a.readPreferredFiles(t, p, preferred, previous)
	}
	if p.loaded || t.actual.ID == "" || a.dir == "" {
		open(p.dir)
		return
	}
	p.loading = true
	p.loadingPlaces = true
	ctx := f.ctx
	name := filepath.Join(a.storageDir(), fmt.Sprintf("places-%x-%t.json", sha256.Sum256([]byte(t.actual.ID)), p.remote))
	rev := p.rev
	a.placesJob(func() {
		var places filePlaces
		data, err := os.ReadFile(name)
		if err == nil {
			err = json.Unmarshal(data, &places)
		}
		a.post(func() {
			if ctx.Err() != nil || p.rev != rev {
				return
			}
			p.loaded = true
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				places = filePlaces{}
				a.notice.Set(failure(a.tr("无法读取收藏", "Could not load favorites") + " · " + err.Error()))
			} else {
				p.storage = name
				for _, dir := range places.Favorites {
					if p.validPlace(dir) {
						p.favorites = append(p.favorites, dir)
					} else if !p.remote && storage.ForeignPath(dir) {
						p.foreignFavorites = append(p.foreignFavorites, dir)
					}
				}
				if !p.validPlace(places.Directory) {
					places.Directory = ""
				}
			}
			open(places.Directory)
		})
	})
}

func (p *filePane) validPlace(dir string) bool {
	return filePaths(p.remote).IsAbs(dir) && utf8.ValidString(dir) && !strings.ContainsRune(dir, 0)
}

func (a *app) savePlaces(p *filePane) {
	name := p.storage
	if name == "" || !p.validPlace(p.dir) {
		return
	}
	snapshot := filePlaces{p.dir, slices.Concat(p.favorites, p.foreignFavorites)}
	a.placesJob(func() {
		if err := writePlaces(name, snapshot); err != nil {
			a.post(func() {
				a.notice.Set(failure(a.tr("无法保存位置", "Could not save locations") + " · " + err.Error()))
			})
		}
	})
}

func writePlaces(name string, places filePlaces) error {
	b, err := json.Marshal(places)
	if err != nil {
		return err
	}
	return storage.Write(name, append(b, '\n'))
}

// MyGo uses the shell item API on Windows and FileManager1 on Linux.
// Never pass a foreign checkpoint path to the host desktop.
func (a *app) revealLocal(name string) {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name || storage.ForeignPath(name) {
		a.notice.Set(failure(a.tr("请先指定本机路径", "Choose a local path first")))
		return
	}
	a.jobs.Go(func() {
		_, err := os.Lstat(name)
		a.post(func() {
			if err != nil {
				a.notice.Set(failure(fileText(err.Error())))
				return
			}
			mygo.Shell.ShowItemInFolder(name)
		})
	})
}
