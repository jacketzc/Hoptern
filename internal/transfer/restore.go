package transfer

import "github.com/jacketzc/Hoptern/internal/remote"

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

// Authorize binds a user action to one exact task. Unlike host reconnect,
// this only reopens admission, leaving other disconnected tasks untouched.
func (m *Manager) Authorize(id string, target remote.Target) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return false
	}
	route := fingerprint(target)
	for _, j := range m.jobs {
		if j.ID == id && j.Route == route && !terminal(j.State) {
			delete(m.blocked, target.ID)
			for _, other := range m.jobs {
				if other.Route == route {
					other.Target = target
					other.mismatch = false
				}
			}
			return true
		}
	}
	return false
}
