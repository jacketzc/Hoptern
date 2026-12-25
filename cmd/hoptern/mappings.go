package main

import (
	"context"
	"errors"
	"net"
	"slices"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

// Only the UI thread owns these entries. A non-nil cancel reserves the rule
// until its old listener and streams are gone, even while stopping.
type mappingRun struct {
	rule     profile.Mapping
	target   remote.Target
	live     *remote.Mapping
	cancel   context.CancelFunc
	stopping bool
	err      error
}

func (a *app) mappingRules() []profile.Mapping {
	return slices.Concat(a.data.Mappings, a.temporaryRules, a.sshConfigMappings)
}

func (a *app) autoMappings(id string) {
	for _, r := range a.data.Mappings {
		if id == "" && r.OnLaunch || id == r.ProfileID && r.OnConnect {
			a.startMapping(r)
		}
	}
}

func (a *app) startMapping(r profile.Mapping) {
	p, ok := a.saved(r.ProfileID)
	if !ok || a.closing || !slices.Contains(a.mappingRules(), r) || a.runs[r.ID].running() {
		return
	}
	target := a.destination(p)
	_, virtual := a.configMapping(r.ID)
	if virtual {
		if ip := net.ParseIP(r.ListenIP); ip != nil && !ip.IsLoopback() && (!r.Valid() || a.sshConfigApproved[r.ID] != target) {
			a.confirmConfigListener(r, target)
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &mappingRun{rule: r, target: target, cancel: cancel}
	a.runs[r.ID] = run
	changed := func() { a.post(func() { bump(a.mappingRev) }) }
	var done <-chan error
	run.live, done, run.err = a.ssh.StartMapping(ctx, run.target, r, a.prompts(a.allData(), p, ""), changed)
	bump(a.mappingRev)
	if run.err != nil {
		cancel()
		run.cancel = nil
		return
	}
	a.jobs.Go(func() {
		err := <-done
		cancel()
		a.post(func() {
			// The rule or its profile may already be gone from the table.
			if errors.Is(err, remote.ErrRemoteCancel) {
				a.warnRemoteCancel(p, r)
			}
			if a.runs[r.ID] != run {
				return
			}
			run.cancel = nil
			if _, present := a.configMapping(r.ID); virtual && !present {
				delete(a.runs, r.ID)
			}
			if !run.stopping || errors.Is(err, remote.ErrRemoteCancel) {
				run.err = err
			}
			bump(a.mappingRev)
		})
	})
}

func (a *app) warnRemoteCancel(p profile.Profile, r profile.Mapping) {
	a.addWarning(warning{
		mappingID: r.ID,
		text: a.tr("远端监听取消未确认，请检查服务器", "Remote cancellation unconfirmed. Check the server") +
			" · " + r.Name + "\n" + endpoint(p) + " · " + a.tr("远端监听", "Remote listen") + " " + r.Listen(),
	})
}

// confirmConfigListener asks before a non-loopback listener from ~/.ssh/config
// is allowed. Approval is session-scoped and never written to profiles.json.
func (a *app) confirmConfigListener(r profile.Mapping, target remote.Target) {
	revision := a.sshConfigRevision
	prompt := a.tr("其他设备可能通过此监听地址访问目标。确认允许此地址？", "Other devices may access targets through this address. Allow this listener?")
	if r.Kind == profile.SOCKS {
		prompt += a.tr(" SOCKS5 无需认证。", " SOCKS5 has no authentication.")
	}
	a.ask(prompt+"\n"+r.Listen(), a.tr("允许监听", "Allow listener"), func() {
		// An ordinal can refer to a different rule after any refresh, even
		// if a deleted rule has since been recreated with the same fields.
		if a.closing || revision != a.sshConfigRevision || !a.currentRoute(target) || a.runs[r.ID].running() {
			return
		}
		i := slices.Index(a.sshConfigMappings, r)
		if i < 0 {
			return
		}
		r.ApprovedIP = r.ListenIP
		if !r.Valid() {
			return
		}
		if a.sshConfigApproved == nil {
			a.sshConfigApproved = map[string]remote.Target{}
		}
		a.sshConfigApproved[r.ID] = target
		a.sshConfigMappings[i] = r
		a.startMapping(r)
	}, nil)
}

func (run *mappingRun) running() bool { return run != nil && run.cancel != nil }
func (a *app) stopMapping(id string) {
	if run := a.runs[id]; run.running() {
		run.stopping = true
		run.cancel()
		bump(a.mappingRev)
	}
}

func (a *app) matchingMappings(id string, source *tab) []*mappingRun {
	var runs []*mappingRun
	for _, run := range a.runs {
		if run.running() && run.rule.ProfileID == id && (source == nil || source.generation == run.live.Generation) {
			runs = append(runs, run)
		}
	}
	return runs
}

func (a *app) dropMappings(id string) {
	for _, t := range a.tabs {
		if t.mappingFilter != nil && t.mappingFilter.Peek() == id {
			t.mappingFilter.Set("")
		}
	}
	for key, run := range a.runs {
		if run.rule.ProfileID == id {
			a.stopMapping(key)
			delete(a.runs, key)
		}
	}
	a.temporaryRules = slices.DeleteFunc(a.temporaryRules, func(r profile.Mapping) bool { return r.ProfileID == id })
	if a.mappingRev != nil {
		bump(a.mappingRev)
	}
}

func (a *app) storeMapping(r profile.Mapping, save bool) {
	if _, ok := a.data.Find(r.ProfileID); !ok {
		return
	}
	if _, virtual := a.configMapping(r.ID); virtual {
		return
	}
	a.temporaryRules = slices.DeleteFunc(a.temporaryRules, func(v profile.Mapping) bool { return v.ID == r.ID })
	if save {
		a.data = a.data.WithMapping(r, false)
		a.save()
	} else {
		a.temporaryRules = append(a.temporaryRules, r)
	}
	if !a.runs[r.ID].running() {
		delete(a.runs, r.ID)
	}
	bump(a.mappingRev)
}

func (a *app) deleteMapping(r profile.Mapping) {
	if _, virtual := a.configMapping(r.ID); virtual {
		return
	}
	msg := a.tr("删除映射？", "Delete mapping?")
	if a.runs[r.ID].running() {
		msg = a.tr("停止映射、关闭转发连接并删除规则？", "Stop mapping, close forwarded connections and delete rule?")
	}
	a.ask(msg+" · "+r.Name, a.tr("删除", "Delete"), func() {
		a.stopMapping(r.ID)
		delete(a.runs, r.ID)
		a.temporaryRules = slices.DeleteFunc(a.temporaryRules, func(v profile.Mapping) bool { return v.ID == r.ID })
		a.data = a.data.WithMapping(r, true)
		a.save()
		bump(a.mappingRev)
	}, nil)
}

func (a *app) mappingStatus(run *mappingRun) string {
	switch {
	case run.running():
		if run.stopping {
			return a.tr("停止中", "Stopping")
		}
		if !run.live.Listening.Load() {
			return a.tr("启动中", "Starting")
		}
		if run.live.TargetFailed.Load() {
			return a.tr("监听中 · 目标连接失败", "Listening · target failed")
		}
		return a.tr("监听中", "Listening")
	case run == nil || run.err == nil:
		return a.tr("已停止", "Stopped")
	case errors.Is(run.err, addressInUse):
		return a.tr("端口占用", "Port in use")
	case errors.Is(run.err, remote.ErrRemoteListen):
		return a.tr("远端拒绝或端口占用", "Remote denied or busy")
	case errors.Is(run.err, remote.ErrRemoteCancel):
		return a.tr("远端取消未确认", "Cancel unconfirmed")
	case errors.Is(run.err, remote.ErrMappingLost):
		return a.tr("连接已断开", "Disconnected")
	default:
		return a.tr("连接或监听失败", "SSH or listen failed")
	}
}
