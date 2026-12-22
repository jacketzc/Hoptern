package main

import (
	"fmt"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/sshconfig"
)

// loadSSHConfig is safe before the UI context exists. A missing or broken
// client configuration leaves an empty, still discoverable read-only group.
func (a *app) loadSSHConfig() error {
	path, err := sshconfig.Path()
	if err != nil {
		return err
	}
	entries, err := sshconfig.Load(path)
	a.sshConfigs = entries
	return err
}

func (a *app) refreshSSHConfig() {
	err := a.loadSSHConfig()
	if err != nil {
		a.notice.Set(failure(a.tr("读取 SSH 配置失败", "Cannot read SSH configuration") + " · " + err.Error()))
	} else if len(a.sshConfigs) == 0 {
		a.notice.Set(message{text: a.tr("SSH 配置中没有主机", "No hosts in SSH configuration")})
	} else {
		a.notice.Set(message{text: fmt.Sprintf(a.tr("已刷新 %d 个连接", "Refreshed %d connections"), len(a.sshConfigs))})
	}
	bump(a.treeRev)
	a.refreshFileRoutes()
}

// configProfile resolves an identity generated from ~/.ssh/config. Those
// profiles are never part of a.data and must not be saved or edited.
func (a *app) configProfile(id string) (profile.Profile, bool) {
	for _, p := range a.sshConfigs {
		if p.ID == id {
			return p, true
		}
	}
	return profile.Profile{}, false
}

// allData is a read-only projection for route resolution. It never replaces
// a.data, so a save cannot persist generated profiles.
func (a *app) allData() profile.Data {
	d := a.data
	d.Profiles = make([]profile.Profile, 0, len(a.data.Profiles)+len(a.sshConfigs))
	d.Profiles = append(d.Profiles, a.data.Profiles...)
	d.Profiles = append(d.Profiles, a.sshConfigs...)
	return d
}

func (a *app) destination(p profile.Profile) remote.Target { return destination(a.allData(), p) }
