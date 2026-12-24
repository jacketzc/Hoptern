package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/storage"
)

type manifest struct {
	Version  int
	Limit    int64
	Records  []record
	Checksum string
}

func fingerprint(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func redact(t remote.Target) remote.Target {
	t.CredentialRef, t.Jump.CredentialRef = "", ""
	return t
}

func validHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (r record) valid() bool {
	if !validHex(r.ID, 32) || !validHex(r.Batch, 32) || !validHex(r.Route, 64) || r.Target.ID == "" || r.Target != redact(r.Target) ||
		!r.savedPaths() || r.Offset < 0 || r.Offset > r.Size {
		return false
	}
	switch r.State {
	case Queued, Waiting, Running, Verifying, Paused, Disconnected, Conflict, Failed, Completed, Canceled:
	default:
		return false
	}
	if r.RecheckUpload && (!r.overwriteCandidate() || r.Committing || r.Replace || !r.ReviewRequired || r.CanOverwrite || r.UploadUnavailable) ||
		r.RecheckLocal && (r.Upload || r.SourceDir || r.Temp != "" || r.Digest != "" && !validHex(r.Digest, 64)) ||
		r.RescanLocal && (r.Upload || !r.SourceDir || r.Scanned) {
		return false
	}
	if r.RenameStage && (!r.Upload || r.Nonce == "" || r.Witness != "") {
		return false
	}
	if v := r.Replacement; v != nil && (!r.overwriteCandidate() || !r.Sealed || !r.Committing || r.Replace ||
		!validHex(v.Before.Digest, 64) || v.Before.Size < 0 || v.Before.Mode != v.Before.Mode.Perm() || r.Published && !v.Attempted || v.Verified && !r.Published) {
		return false
	}
	if r.LinkCommit && (!r.RenameStage || !r.Sealed || !r.Committing || r.Replace || r.ExpectedDigest == "" || r.ExpectedDigest != r.Digest) {
		return false
	}
	if r.Published && (!r.Committing || !r.Sealed || r.Temp == "") {
		return false
	}
	if r.Sealed && (!r.Upload || r.Nonce == "" || r.Offset != r.Size) {
		return false
	}
	if r.Temp == "" {
		return !r.Committing && (r.Offset == 0 || !r.Upload && r.State == Completed && r.Offset == r.Size && validHex(r.Digest, 64))
	}
	if r.Upload && r.Nonce != "" {
		id := strings.TrimSuffix(strings.TrimPrefix(path.Base(path.Dir(r.Temp)), ".hoptern-"), ".stage")
		return validHex(id, 32) && validHex(r.Nonce, 32) && (r.Witness == "" || validHex(r.Witness, 32)) &&
			r.Temp == remotePartial(r.Destination, id) && path.Dir(r.Temp) != r.Destination && !r.Directory &&
			r.HostKey != "" && validHex(r.Digest, 64) && (!r.Committing || r.Offset == r.Size)
	}
	if !r.Upload && storage.ForeignPath(r.Destination) {
		if !storage.ForeignPath(r.Temp) || savedDir(false, r.Temp) != savedDir(false, r.Destination) {
			return false
		}
		base := r.Temp[strings.LastIndexAny(r.Temp, `/\`)+1:]
		id := strings.TrimSuffix(strings.TrimPrefix(base, ".hoptern-"), ".part")
		return validHex(id, 32) && base == ".hoptern-"+id+".part" && r.Temp != r.Destination && !r.Directory && r.HostKey != "" && validHex(r.Digest, 64) && (!r.Committing || r.Offset == r.Size)
	}
	id := strings.TrimSuffix(strings.TrimPrefix(Paths(r.Upload).Base(r.Temp), ".hoptern-"), ".part")
	return validHex(id, 32) && r.Temp == Paths(r.Upload).partial(r.Destination, id) && r.Temp != r.Destination && !r.Directory &&
		r.HostKey != "" && validHex(r.Digest, 64) && (!r.Committing || r.Offset == r.Size)
}

func readManifest(name string) (manifest, error) {
	var data manifest
	info, err := os.Lstat(name)
	if err != nil {
		return data, err
	}
	invalid := errors.New("invalid transfer checkpoint manifest")
	if !info.Mode().IsRegular() {
		return data, invalid
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return data, err
	}
	if json.Unmarshal(b, &data) != nil || data.Version != 1 || data.Limit < 0 {
		return data, invalid
	}
	checksum := data.Checksum
	data.Checksum = ""
	if checksum != fingerprint(data) {
		return data, invalid
	}
	if !data.validRecords() {
		return data, invalid
	}
	return data, nil
}

func (data manifest) validRecords() bool {
	seen := make(map[string]record)
	for _, r := range data.Records {
		if _, dup := seen[r.ID]; dup || !r.valid() {
			return false
		}
		if r.Parent != "" {
			p, ok := seen[r.Parent]
			if !ok || !p.Directory || p.Route != r.Route || r.Upload != p.Upload || p.Batch != r.Batch ||
				savedDir(!r.Upload, r.Source) != p.Source || savedDir(r.Upload, r.Destination) != p.Destination {
				return false
			}
		}
		seen[r.ID] = r
	}
	return true
}

func (m *Manager) load() error {
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(m.dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("unsafe transfer storage directory")
	}
	if err = os.Chmod(m.dir, 0700); err != nil {
		return err
	}
	name := filepath.Join(m.dir, "tasks.json")
	data, err := readManifest(name)
	if err != nil {
		backup, e := readManifest(name + ".bak")
		if errors.Is(err, os.ErrNotExist) && errors.Is(e, os.ErrNotExist) {
			return nil
		}
		if e != nil {
			return fmt.Errorf("cannot restore transfers: %w", errors.Join(err, e))
		}
		data = backup
	}
	m.limit = data.Limit
	jobs := make([]*job, 0, len(data.Records))
	for _, r := range data.Records {
		if r.State == Canceled && r.Reason == CancelChecking {
			r.Reason = CancelIncomplete
		}
		if r.Upload && r.Policy == "overwrite" {
			r.Policy = ""
		}
		// v0.1.1 did not classify remote conflicts. Keep the conflict
		// actionable offline and recheck metadata on a matching lease.
		if r.State == Conflict && r.overwriteCandidate() && !r.Committing && !r.CanOverwrite && !r.UploadUnavailable {
			r.RecheckUpload, r.ReviewRequired = true, true
			r.Reason = "重新检查目标以确定能否覆盖 / Recheck the destination to see if overwrite is available"
			r.Replace, r.Existing, r.Policy = false, nil, ""
		}
		if active(r.State) {
			r.State, r.Reason = Disconnected, "reconnect to verify saved transfer"
		}
		if !r.validPaths() && !terminal(r.State) {
			r.State, r.Reason = Paused, "请选择本机路径 / Choose a local path"
		}
		r.Speed = 0
		jobs = append(jobs, &job{record: r})
	}
	m.appendJobs(jobs, "")
	return nil
}

// Retain terminal records needed by unfinished trees and pending scans.
// They form the durable set of already scanned and committed names.
func (m *Manager) snapshotForDisk() manifest {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := manifest{Version: 1, Limit: m.limit}
	keep := m.retainedTrees()
	for _, j := range m.jobs {
		if !keep[j.ID] && !keep[j.Parent] {
			continue
		}
		keep[j.ID] = true
		r := j.record
		r.review, r.approved, r.ReviewID, r.reviewing = nil, nil, "", false
		r.Target = redact(r.Target)
		r.Speed = 0
		d.Records = append(d.Records, r)
	}
	return d
}

func (m *Manager) save() error {
	d := m.snapshotForDisk()
	// Never replace both recovery copies with a snapshot we cannot load.
	if !d.validRecords() {
		return errors.New("invalid transfer checkpoint records")
	}
	d.Checksum = fingerprint(d)
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	// Both copies must contain the intent before a rename can proceed.
	for _, name := range []string{"tasks.json", "tasks.json.bak"} {
		if err = storage.WriteDurable(filepath.Join(m.dir, name), data); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) changed() {
	select {
	case m.dirty <- struct{}{}:
	default:
	}
}

// Barriers are used only by workers. The writer serializes state changes,
// periodic progress and the final snapshot, with no disk I/O on UI threads.
func (m *Manager) flush(ctx context.Context) error {
	reply := make(chan error, 1)
	select {
	case m.barrier <- reply:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) writer() {
	defer close(m.done)
	var pending <-chan time.Time
	for {
		select {
		case <-m.dirty:
			if pending == nil {
				pending = time.After(100 * time.Millisecond)
			}
		case <-pending:
			pending = nil
			m.reportSave(m.save())
		case reply := <-m.barrier:
			pending = nil
			err := m.save()
			m.reportSave(err)
			reply <- err
		case <-m.drained:
			m.closeErr = m.save()
			return
		}
	}
}

func (m *Manager) reportSave(err error) {
	if err == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if active(j.State) && !j.Scanned && !j.Committing {
			j.stop(Failed, "checkpoint save failed: "+err.Error())
		}
	}
}
