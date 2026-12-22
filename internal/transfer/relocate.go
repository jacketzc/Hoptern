package transfer

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/jacketzc/Hoptern/internal/storage"
)

// Only interpret a foreign path lexically when validating an old manifest.
// It can never reach a filesystem operation.
func savedDir(remote bool, name string) string {
	if !remote && storage.ForeignPath(name) {
		if strings.HasPrefix(name, "/") {
			return path.Dir(name)
		}
		return name[:strings.LastIndex(name, `\`)]
	}
	return Paths(remote).Dir(name)
}

func (r record) savedPaths() bool {
	if r.validPaths() {
		return true
	}
	if !storage.ForeignPath(r.LocalPath()) {
		return false
	}
	if r.Upload {
		return Paths(true).valid(r.Destination)
	}
	return Paths(true).valid(r.Source)
}

// Relocate changes a stopped tree as one transaction. Never replay a child
// that was published or lose a pending commit. Old local partials stay put.
func (m *Manager) Relocate(id, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing || !Paths(false).valid(name) {
		return os.ErrInvalid
	}
	updated := map[string]record{}
	for _, j := range m.jobs {
		parent, child := updated[j.Parent]
		if j.ID != id && !child {
			continue
		}
		if !child && (j.Parent != "" || terminal(j.State)) || j.cancel != nil || !terminal(j.State) && (j.Committing || j.Published || active(j.State) && !j.Scanned) {
			return errors.New("pause the tree and finish pending commits first")
		}
		r := j.record
		local := name
		if child {
			component := filepath.Base(r.LocalPath())
			if storage.ForeignPath(r.LocalPath()) {
				// A previous conflict may already have been renamed locally.
				if strings.HasPrefix(r.LocalPath(), "/") {
					component = path.Base(r.LocalPath())
				} else {
					component = r.LocalPath()[strings.LastIndex(r.LocalPath(), `\`)+1:]
				}
			}
			if !Paths(false).ValidName(component) {
				return errors.New("invalid child name, select the tree again")
			}
			local = filepath.Join(parent.LocalPath(), component)
		}
		if r.Upload {
			r.Source = local
		} else {
			r.Destination = local
			// Terminal children are retained to prevent replay. Their old
			// partials are not checkpoints for the newly selected directory.
			r.Temp, r.Digest, r.Offset, r.Committing = "", "", 0, false
			r.Replace, r.Existing, r.Owner = false, nil, objectID{}
			if !child {
				r.NameConflict = false
			}
		}
		if !terminal(r.State) {
			r.Policy = ""
			r.State, r.PausedBy, r.Reason = Paused, id, "local path changed, resume to verify"
		}
		check := r
		check.Target = redact(check.Target)
		if !check.valid() {
			return os.ErrInvalid
		}
		updated[r.ID] = r
	}
	if len(updated) == 0 {
		return os.ErrNotExist
	}
	for _, j := range m.jobs {
		if r, ok := updated[j.ID]; ok {
			j.record = r
		}
	}
	m.changed()
	return nil
}
