package transfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path"

	"golang.org/x/sys/unix"
)

// Parents precede children, so one reverse pass resolves nested directories.
// Scanned parents never occupy a connection while waiting for children.
func (m *Manager) settleDirectories() {
	pending := make(map[string]bool)
	failed := make(map[string]bool)
	for i := len(m.jobs) - 1; i >= 0; i-- {
		j := m.jobs[i]
		if j.Scanned && j.State != Canceled {
			switch {
			case !pending[j.ID]:
				j.State, j.Reason = Completed, ""
			case j.State == Paused || j.State == Disconnected:
			case failed[j.ID]:
				j.State, j.Reason = Failed, "one or more child transfers failed"
			default:
				j.State, j.Reason = Running, ""
			}
		}
		if !terminal(j.State) {
			pending[j.Parent] = true
			if j.State == Failed {
				failed[j.Parent] = true
			}
		}
	}
}

func aggregate(tasks []Task) {
	index := make(map[string]int)
	for i, t := range tasks {
		index[t.ID] = i
	}
	for i := len(tasks) - 1; i >= 0; i-- {
		t := tasks[i]
		if parent, ok := index[t.Parent]; ok {
			tasks[parent].Size += t.Size
			tasks[parent].Offset += t.Offset
			tasks[parent].Speed += t.Speed
		}
	}
}

func (m *Manager) scan(ctx context.Context, r *record, src, dst filesystem) error {
	info, err := dst.stat(r.Destination)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if dst.client == nil {
			parent, e := dst.open(path.Dir(r.Destination), os.O_RDONLY|unix.O_DIRECTORY)
			if e != nil {
				return e
			}
			err = unix.Mkdirat(int(parent.(*os.File).Fd()), path.Base(r.Destination), 0700)
			parent.Close()
		} else {
			err = dst.client.Mkdir(r.Destination)
		}
		if err != nil {
			return err
		}
	case err != nil:
		return err
	case !info.IsDir():
		r.ExistingSize, r.ExistingModified = info.Size(), info.ModTime()
		return errors.Join(errConflict, errors.New("directory requires a different name"))
	}
	// Re-enumerate after interruption, deduplicating by original child name
	// even when the user chose a different destination for a conflict.
	seen := make(map[string]bool)
	m.mu.Lock()
	for _, j := range m.jobs {
		if j.Parent == r.ID {
			seen[path.Base(j.Source)] = true
		}
	}
	m.mu.Unlock()
	const count = 64
	add := func(entries []os.FileInfo) error {
		children := make([]*job, 0, len(entries))
		for _, e := range entries {
			name := e.Name()
			if !basename(name) {
				return errors.New("unsafe directory entry")
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			child := r.Request
			child.SourceDir = e.IsDir()
			child.Source = path.Join(r.Source, name)
			child.Destination = path.Join(r.Destination, name)
			children = append(children, newJob(child, r.Batch, r.ID, r.Route))
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, j := range m.jobs {
			if j.ID == r.ID {
				for _, c := range children {
					c.Policy = j.Policy
				}
				break
			}
		}
		m.jobs = append(m.jobs, children...)
		m.schedule()
		return nil
	}
	if src.client != nil {
		// pkg/sftp exposes one listing per directory. Publish in bounded groups.
		entries, err := src.client.ReadDirContext(ctx, r.Source)
		if err != nil {
			return err
		}
		for len(entries) > 0 {
			n := min(count, len(entries))
			if err := add(entries[:n]); err != nil {
				return err
			}
			entries = entries[n:]
		}
		return nil
	}
	dir, err := src.open(r.Source, os.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		entries, err := dir.(*os.File).Readdir(count)
		if len(entries) > 0 {
			if e := add(entries); e != nil {
				return e
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
