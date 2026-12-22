package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/managedkeys"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// Called only by the writer. A failure after rename must never roll back a
// visible profile. Retain the journal and defer cleanup until a later save.
func (a *app) settleKeys(d profile.Data, remove string) bool {
	if len(a.restore.Pending)+len(d.Retired)+len(a.restore.Keys) == 0 && !a.restore.dirty {
		return true
	}
	warn := func() {
		a.notice.Set(failure(a.tr("清理未完成，将稍后重试", "Cleanup pending. Hoptern will retry.")))
	}
	if managedkeys.SyncDir(a.dir) != nil {
		a.post(warn)
		return false
	}
	prompts, err := a.restore.settle(a.dir, a.storageDir(), d, remove)
	if err != nil {
		a.post(warn)
	}
	for _, key := range prompts {
		a.post(func() { a.offerKeyRemoval(key) })
	}
	return true
}

func (a *app) offerKeyRemoval(key managedkeys.Record) {
	root := a.storageDir()
	if usedKey(root, key, a.data) {
		return
	}
	a.show(&dialog{build: func() {
		ui.Text(a.tr("已没有连接使用此托管私钥。要从本机删除它吗？", "No saved connection uses this managed private key. Delete it from this computer?"))
		ui.Text(key.Path(root))
		ui.PrimaryButton(a.tr("保留私钥", "Keep private key")).OnClick(a.finish)
		ui.Button(a.tr("删除私钥", "Delete private key")).OnClick(func() {
			if a.writing || a.closing {
				return
			}
			if usedKey(root, key, a.data) {
				a.finish()
				return
			}
			// Serialize consent with the latest profile snapshot. Don't let a
			// coalesced preference update displace this decision.
			a.writing = true
			select {
			case <-a.saves:
			default:
			}
			a.saves <- writeRequest{previous: a.data, data: a.data, removeKey: key.Name, complete: func(_ profile.Data, err error) {
				a.writing = false
				a.finish()
				if err != nil {
					a.notice.Set(failure(a.tr("私钥已保留，无法保存配置", "Key kept. Could not save configuration.")))
				}
				a.save()
			}}
		})
	}})
}
