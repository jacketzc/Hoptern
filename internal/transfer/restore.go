package transfer

import (
	"slices"

	"github.com/jacketzc/Hoptern/internal/remote"
)

// RestoreTargets runs once before the UI starts. Match the entire original
// route (including both credential versions) before restoring in-memory refs.
// Opening a new shell or browser must not silently resume historical work.
func (m *Manager) RestoreTargets(targets map[string]remote.Target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	roots := make(map[string]string)
	for _, j := range m.jobs {
		roots[j.ID] = j.ID
		if j.Parent != "" {
			roots[j.ID] = roots[j.Parent]
		}
		target, ok := targets[j.Target.ID]
		j.mismatch = !ok || fingerprint(target) != j.Route
		if !j.mismatch {
			j.Target = target
		}
		if terminal(j.State) {
			continue
		}
		if j.State == Disconnected {
			j.State = Paused
			j.Reason = "saved transfer, resume to verify"
			if j.PausedBy == "" {
				j.PausedBy = roots[j.ID]
			}
		}
		if j.mismatch {
			j.Reason = "profile or connection settings changed"
		}
	}
}

// An earlier version can only keep an already bound job. Redacted or
// mismatched manifests still need an exact original route to be restored.
func (j *job) rememberedRoute(current remote.Target, previous []remote.Target) bool {
	return !j.mismatch && slices.Contains(previous, j.Target) &&
		redact(j.Target) == redact(current) && fingerprint(j.Target) == j.Route
}

// Authorize binds a user action to one exact task. Unlike host reconnect,
// this only reopens admission, leaving other disconnected tasks untouched.
func (m *Manager) Authorize(id string, target remote.Target, remembered ...remote.Target) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return false
	}
	route := fingerprint(target)
	for _, j := range m.jobs {
		if j.ID != id || terminal(j.State) {
			continue
		}
		if j.Route == route {
			delete(m.blocked, target.ID)
			for _, other := range m.jobs {
				if other.Route == route {
					other.Target = target
					other.mismatch = false
				}
			}
			return true
		}
		if j.rememberedRoute(target, remembered) {
			delete(m.blocked, target.ID)
			return true
		}
		return false
	}
	return false
}
