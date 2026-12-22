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
	if p.loaded || t.actual.ID == "" || a.dir == "" {
		a.readFiles(t, p, p.dir)
		return
	}
	p.loading = true
	ctx := f.ctx
	name := filepath.Join(a.dir, fmt.Sprintf("places-%x-%t.json", sha256.Sum256([]byte(t.actual.ID)), p.remote))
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
					}
				}
				if !p.validPlace(places.Directory) {
					places.Directory = ""
				}
			}
			a.readFiles(t, p, places.Directory)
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
	snapshot := filePlaces{p.dir, slices.Clone(p.favorites)}
	a.placesJob(func() {
		if err := writePlaces(name, snapshot); err != nil {
			a.post(func() {
				a.notice.Set(failure(a.tr("无法保存位置", "Could not save locations") + " · " + err.Error()))
			})
		}
	})
}

func writePlaces(name string, places filePlaces) error {
	file, err := os.CreateTemp(filepath.Dir(name), ".places-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(places)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), name)
}
