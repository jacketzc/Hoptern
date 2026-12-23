package main

import (
	"fmt"
	"strconv"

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
	return a.loadSSHConfigFrom(path)
}

func (a *app) loadSSHConfigFrom(path string) error {
	entries, forwards, err := sshconfig.LoadWithForwards(path)
	a.sshConfigRevision++
	a.sshConfigApproved = nil
	a.sshConfigs = entries
	a.sshConfigMappings = buildConfigMappings(entries, forwards)
	return err
}

func buildConfigMappings(entries []profile.Profile, forwards map[string][]sshconfig.Forward) []profile.Mapping {
	var rules []profile.Mapping
	for _, p := range entries {
		for i, f := range forwards[p.Name] {
			id := p.ID + ":forward:" + strconv.Itoa(i)
			r := profile.Mapping{
				ID: id, ProfileID: p.ID, Name: sshconfig.ForwardName(f),
				Kind: f.Kind, ListenIP: f.ListenIP, Port: f.Port,
				Host: f.Host, TargetPort: f.TargetPort,
			}
			rules = append(rules, r)
		}
	}
	return rules
}

func (a *app) refreshSSHConfig() {
	a.refreshSSHConfigUsing(a.loadSSHConfig)
}

func (a *app) refreshSSHConfigUsing(load func() error) {
	previous := a.sshConfigMappings
	err := load()
	if err != nil {
		a.notice.Set(failure(a.tr("读取 SSH 配置失败", "Cannot read SSH configuration") + " · " + err.Error()))
	} else if len(a.sshConfigs) == 0 {
		a.notice.Set(message{text: a.tr("SSH 配置中没有主机", "No hosts in SSH configuration")})
	} else {
		msg := fmt.Sprintf(a.tr("已刷新 %d 个连接", "Refreshed %d connections"), len(a.sshConfigs))
		if n := len(a.sshConfigMappings); n > 0 {
			msg += fmt.Sprintf(a.tr(" · %d 个映射", " · %d mappings"), n)
		}
		a.notice.Set(message{text: msg})
	}
	for _, old := range previous {
		for _, tab := range a.tabs {
			delete(tab.mappingMarks, old.ID)
		}
		run := a.runs[old.ID]
		if !run.running() {
			delete(a.runs, old.ID)
			continue
		}
		next, ok := a.configMapping(old.ID)
		// Consent and comment labels are projection metadata, not listener settings.
		next.Name, next.ApprovedIP = run.rule.Name, run.rule.ApprovedIP
		if !ok || next != run.rule || !a.currentRoute(run.target) {
			// Keep the slot reserved until the asynchronous completion reports cleanup.
			a.stopMapping(old.ID)
		}
	}
	bump(a.treeRev)
	if a.mappingRev != nil {
		bump(a.mappingRev)
	}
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

// configMapping identifies a read-only forwarding rule generated from
// ~/.ssh/config. It is never saved into a.data.
func (a *app) configMapping(id string) (profile.Mapping, bool) {
	for _, r := range a.sshConfigMappings {
		if r.ID == id {
			return r, true
		}
	}
	return profile.Mapping{}, false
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
