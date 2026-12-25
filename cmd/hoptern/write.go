package main

import (
	"context"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/credential"
	"github.com/jacketzc/Hoptern/internal/profile"
)

type writeRequest struct {
	previous, data profile.Data
	id, input      string
	ctx            context.Context
	secrets        map[string]string
	keys           map[string][]byte
	choice         keyDecision
	complete       func(profile.Data, error)
}

func (a *app) writer() {
	a.writeLoop(credential.New())
}

func (a *app) writeLoop(store vault) {
	if a.startupSnapshot != nil {
		a.settleKeys(*a.startupSnapshot, keyDecision{})
		a.startupSnapshot = nil
	}
	// A snapshot can be queued while a slow deletion is in flight. A missing
	// pending item cannot prove successful deletion on a later retry. Keep
	// confirmed removals authoritative for normal writes and rollbacks.
	removed := make(map[profile.Retired]bool)
	filter := func(d *profile.Data) {
		if len(removed) > 0 {
			d.Retired = slices.DeleteFunc(slices.Clone(d.Retired), func(v profile.Retired) bool { return removed[v] })
		}
	}
	for req := range a.saves {
		filter(&req.previous)
		filter(&req.data)
		d, err := a.restore.commit(req, a.dir, a.storageDir(), store)
		req.input, req.secrets, req.keys = "", nil, nil
		a.saveErr = err
		if done := req.complete; done != nil {
			snapshot := d
			a.post(func() { done(snapshot, err) })
		} else if err != nil {
			a.post(func() {
				a.notice.Set(failure(a.tr("写入失败，改动尚未保存", "Write failed, changes unsaved")))
			})
		}
		if err != nil {
			continue
		}
		if !a.settleKeys(d, req.choice) || len(d.Retired) == 0 {
			continue
		}
		pending := cleanup(d, store)
		if len(pending) < len(d.Retired) {
			var confirmed []profile.Retired
			for _, v := range d.Retired {
				if !slices.Contains(pending, v) {
					removed[v] = true
					confirmed = append(confirmed, v)
				}
			}
			d.Retired = pending
			if d.Save(a.dir) == nil {
				a.post(func() {
					a.data.Retired = slices.DeleteFunc(slices.Clone(a.data.Retired), func(v profile.Retired) bool { return slices.Contains(confirmed, v) })
				})
			} else {
				a.post(func() { a.notice.Set(failure(a.tr("清理记录写入失败", "Could not save cleanup status"))) })
			}
		}
		if len(pending) > 0 {
			a.post(func() { a.notice.Set(message{text: a.tr("凭据清理待重试", "Credential cleanup pending")}) })
		}
	}
}

func (a *app) save() {
	if a.closing {
		return
	}
	a.refreshFileRoutes()
	bump(a.treeRev)
	if a.writing {
		return
	}
	select {
	case <-a.saves:
	default:
	}
	a.saves <- writeRequest{data: a.data}
}

// Keep the editor open until the writer accepts the draft. Recent successes are
// the only profile updates allowed while the modal transaction runs.
func (a *app) persistEditorProfile(d profile.Data, id, credential string, problem *ui.Signal[message], done func(profile.Profile)) {
	if a.writing {
		return
	}
	a.writing = true
	req := writeRequest{previous: a.data, data: d}
	progress := a.tr("正在保存连接…", "Saving connection…")
	rejected := a.tr("保存失败，请检查配置目录并重试", "Save failed. Check the configuration directory and retry.")
	if credential != "" {
		req.id, req.input = id, credential
		progress = a.tr("正在写入密钥环…", "Saving in keyring…")
		rejected = a.tr("保存失败，请检查密钥环与配置目录或取消勾选后仅本次输入", "Save failed. Check keyring and configuration directory or uncheck to use session input.")
	}
	problem.Set(message{text: progress})
	owner := a.dialogs[0]
	select {
	case <-a.saves:
	default:
	}
	req.complete = func(saved profile.Data, err error) {
		a.writing = false
		if err != nil {
			a.data.Retired = saved.Retired
			problem.Set(failure(rejected))
			a.save()
			return
		}
		recentChanged := !slices.Equal(saved.Recent, a.data.Recent)
		saved.Recent = a.data.Recent
		a.data = saved
		if len(a.dialogs) > 0 && a.dialogs[0] == owner {
			q, _ := saved.Find(id)
			done(q)
		}
		if recentChanged {
			a.save()
		} else {
			a.refreshFileRoutes()
			bump(a.treeRev)
		}
	}
	a.saves <- req
}
