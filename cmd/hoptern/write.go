package main

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/credential"
	"github.com/jacketzc/Hoptern/internal/profile"
)

type writeRequest struct {
	previous, data profile.Data
	id, input      string
	complete       func(profile.Data, error)
}

func (a *app) writer() {
	store := credential.New()
	for req := range a.saves {
		d, err := persist(req.previous, req.data, a.dir, req.id, req.input, store)
		req.input = ""
		if done := req.complete; done != nil {
			snapshot := d
			a.post(func() { done(snapshot, err) })
		} else if err != nil {
			a.post(func() { a.notice.Set(a.tr("写入失败，改动尚未保存", "Write failed, changes unsaved")) })
		}
		if err != nil || len(d.Retired) == 0 {
			continue
		}
		pending := cleanup(d, store)
		if len(pending) < len(d.Retired) {
			previous := d.Retired
			d.Retired = pending
			if d.Save(a.dir) == nil {
				a.post(func() {
					if slices.Equal(a.data.Retired, previous) {
						a.data.Retired = pending
					}
				})
			}
		}
		if len(pending) > 0 {
			a.post(func() { a.notice.Set(a.tr("凭据清理待重试", "Credential cleanup pending")) })
		}
	}
}

func (a *app) save() {
	if a.closing {
		return
	}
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

// Keep the editor open through a credential write. Recent successes are
// the only profile updates allowed while the modal transaction runs.
func (a *app) remember(d profile.Data, p profile.Profile, input string, problem *ui.Signal[string], done func(profile.Profile)) {
	if a.writing {
		return
	}
	a.writing = true
	problem.Set(a.tr("正在写入密钥环…", "Saving in keyring…"))
	owner := a.dialogs[0]
	select {
	case <-a.saves:
	default:
	}
	a.saves <- writeRequest{previous: a.data, data: d, id: p.ID, input: input, complete: func(saved profile.Data, err error) {
		a.writing = false
		if err != nil {
			a.data.Retired = saved.Retired
			problem.Set(a.tr("保存失败，请检查密钥环与配置目录或取消勾选后仅本次输入", "Save failed. Check keyring and configuration directory or uncheck to use session input."))
			a.save()
		} else {
			saved.Recent = a.data.Recent
			a.data = saved
			a.save()
			if len(a.dialogs) > 0 && a.dialogs[0] == owner {
				q, _ := saved.Find(p.ID)
				done(q)
			}
		}
	}}
}
