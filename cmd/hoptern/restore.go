package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jacketzc/Hoptern/internal/managedkeys"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/storage"
)

// The profile snapshot is the commit point. Journal only ownership and
// compensation metadata. Never infer ownership by scanning paths or files.
type managedKey struct {
	managedkeys.Record
	State   string
	offered bool // Process-local only. An unanswered question survives restart.
}

const (
	writingKey  = "writing"
	stagedKey   = "staged"
	activeKey   = "active"
	promptKey   = "prompt"
	keptKey     = "kept"
	deletingKey = "deleting"
)

type restoreJournal struct {
	Keys    []managedKey
	Pending []profile.Retired
	dirty   bool
}

type journalVault interface {
	PutJournaled(context.Context, string, string, string, func(string) error) (string, error)
}

func (j *restoreJournal) put(ctx context.Context, dir string, store vault, id, binding, secret string) (string, error) {
	start := len(j.Pending)
	record := func(ref string) error {
		j.Pending = append(j.Pending, profile.Retired{ID: id, Binding: binding, Ref: ref})
		j.dirty = true
		return j.flush(dir)
	}
	var ref string
	var err error
	if native, ok := store.(journalVault); ok {
		ref, err = native.PutJournaled(ctx, id, binding, secret, record)
		// An empty result confirms that no item needs compensation.
		if len(j.Pending) > start {
			j.Pending = j.Pending[:start]
			j.dirty = true
		}
	} else {
		ref, err = store.Put(ctx, id, binding, secret)
	}
	if ref != "" {
		err = errors.Join(err, record(ref))
	}
	if err == nil && (ref == "" || strings.HasPrefix(ref, "pending:")) {
		err = profile.Invalid
	}
	return ref, err
}

func (j *restoreJournal) flush(dir string) error {
	if !j.dirty {
		return nil
	}
	b, err := json.Marshal(j)
	if err == nil {
		err = storage.WriteDurable(filepath.Join(dir, "restore.json"), append(b, '\n'))
	}
	j.dirty = err != nil
	return err
}

func sameCredential(ref, other string) bool {
	return strings.TrimPrefix(ref, "pending:") == strings.TrimPrefix(other, "pending:")
}

func queueRetirement(d *profile.Data, v profile.Retired) {
	if p, ok := d.Find(v.ID); ok && sameCredential(p.CredentialRef, v.Ref) {
		return
	}
	for _, old := range d.Retired {
		if old.ID == v.ID && old.Binding == v.Binding && sameCredential(old.Ref, v.Ref) {
			return
		}
	}
	d.Retired = append(d.Retired, v)
}

// Called under both application locks, before any new saves. A crash can
// leave the same journal on either side of the profiles.json rename.
func (j *restoreJournal) resume(dir string, d *profile.Data) error {
	path := filepath.Join(dir, "restore.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return profile.Invalid
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, j); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, key := range j.Keys {
		if !key.Valid() || seen[key.Name] {
			return profile.Invalid
		}
		seen[key.Name] = true
		switch key.State {
		case activeKey, promptKey, keptKey, writingKey, stagedKey, deletingKey:
		default:
			return profile.Invalid
		}
	}
	// A live reference proves its create was committed. Do not carry it
	// forward into the journal of a later replacement.
	j.Pending = slices.DeleteFunc(j.Pending, func(v profile.Retired) bool {
		if p, ok := d.Find(v.ID); ok && sameCredential(p.CredentialRef, v.Ref) {
			j.dirty = true
			return true
		}
		queueRetirement(d, v)
		return false
	})
	return nil
}

func usedKey(root string, r managedkeys.Record, d profile.Data) bool {
	for _, p := range d.Profiles {
		if r.Matches(root, p.KeyPath) {
			return true
		}
	}
	return false
}

type keyDecision struct {
	name   string
	remove bool
}

func referencedKey(root string, r managedkeys.Record, d profile.Data) (bool, error) {
	if usedKey(root, r, d) {
		return true, nil
	}
	var unresolved error
	for _, p := range d.Profiles {
		if p.KeyPath == "" {
			continue
		}
		alias, err := r.Alias(root, p.KeyPath)
		if err != nil {
			unresolved = err
			continue
		}
		if alias {
			return true, nil
		}
	}
	return false, unresolved
}

// A kept key can be used again. Only a transition away from the last
// reference offers deletion. Consent is recorded before attempting removal.
func (j *restoreJournal) settle(dir, root string, d profile.Data, choice keyDecision) ([]managedkeys.Record, error) {
	var prompts []managedkeys.Record
	var problem error
	eligible := make(map[string]bool)
	for i, k := range j.Keys {
		state := k.State
		used, err := referencedKey(root, k.Record, d)
		if err != nil {
			// Even a previously confirmed deletion must wait until every
			// remaining profile can be ruled out.
			problem = err
			continue
		}
		switch {
		case used:
			state = activeKey
			j.Keys[i].offered = false
		case state == activeKey:
			state = promptKey
		case state == promptKey && k.Name == choice.name:
			state = keptKey
			if choice.remove {
				state = deletingKey
			}
		}
		if state == promptKey && !k.offered {
			j.Keys[i].offered = true
			prompts = append(prompts, k.Record)
		}
		if state == writingKey || state == stagedKey || state == deletingKey {
			eligible[k.Name] = true
		}
		if state != k.State {
			j.Keys[i].State = state
			j.dirty = true
		}
	}
	if err := j.flush(dir); err != nil {
		return prompts, err
	}
	j.Keys = slices.DeleteFunc(j.Keys, func(k managedKey) bool {
		if !eligible[k.Name] {
			return false
		}
		if err := k.Check(root, true, k.State == writingKey); err != nil {
			problem = err
			return false
		}
		j.dirty = true
		return true
	})
	return prompts, errors.Join(problem, j.flush(dir))
}

func (j *restoreJournal) stage(dir, root string, raw []byte) (managedkeys.Record, error) {
	digest := managedkeys.Digest(raw)
	for _, k := range j.Keys {
		if k.Digest == digest && k.Check(root, false, false) == nil {
			return k.Record, nil
		}
	}
	key, err := managedkeys.Create(root, raw, func(r managedkeys.Record) error {
		j.Keys = append(j.Keys, managedKey{Record: r, State: writingKey})
		j.dirty = true
		return j.flush(dir)
	})
	if err == nil {
		// Only an interrupted Create may leave a short file. Once staging
		// completes, rollback must also verify the full content digest.
		j.Keys[len(j.Keys)-1].State = stagedKey
		j.dirty = true
	}
	return key, err
}

func (req writeRequest) validate() error {
	ids := make(map[string]bool)
	for _, p := range req.data.Profiles {
		if p.ID == "" || ids[p.ID] {
			return profile.Invalid
		}
		ids[p.ID] = true
		_, key := req.keys[p.ID]
		_, secret := req.secrets[p.ID]
		if !key && !secret {
			continue
		}
		if key {
			// Stage replaces the source path before binding or publication.
			// Preserve the inferred method while validating this local copy.
			p.Auth, p.KeyPath = p.Method(), ""
		}
		if p.Prepare() != nil || !req.data.ValidJump(p) {
			return profile.Invalid
		}
		if key && (p.Method() != "key" || len(req.keys[p.ID]) == 0) {
			return profile.Invalid
		}
		if secret && (req.secrets[p.ID] == "" || (p.Method() != "password" && p.Method() != "key")) {
			return profile.Invalid
		}
		if p.Method() == "key" && !key && p.KeyPath == "" {
			return profile.Invalid
		}
	}
	for id := range req.keys {
		if !ids[id] {
			return profile.Invalid
		}
	}
	for id := range req.secrets {
		if !ids[id] {
			return profile.Invalid
		}
	}
	return nil
}

func (j *restoreJournal) commit(req writeRequest, dir, root string, store vault) (profile.Data, error) {
	previous, d := req.previous, req.data
	if req.id != "" {
		req.secrets = map[string]string{req.id: req.input}
	}
	if err := j.flush(dir); err != nil {
		return previous, err
	}
	if len(j.Pending) > 0 {
		d.Retired = slices.Clone(d.Retired)
		for _, v := range j.Pending {
			queueRetirement(&d, v)
		}
	}
	publish := func() error {
		if req.ctx != nil && req.ctx.Err() != nil {
			return req.ctx.Err()
		}
		if err := d.Save(dir); err != nil {
			return err
		}
		// The writer syncs the configuration directory before flushing
		// these changes. On disk, recovery can still see the old journal.
		if len(j.Pending) > 0 {
			j.Pending = nil
			j.dirty = true
		}
		return nil
	}
	if len(req.keys) == 0 && len(req.secrets) == 0 {
		if err := publish(); err != nil {
			return previous, err
		}
		return d, nil
	}
	if err := req.validate(); err != nil {
		return previous, err
	}
	ctx := req.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	first := len(j.Keys)
	start := len(j.Pending)
	rollback := func(cause error) (profile.Data, error) {
		// Prior failed cleanup and committed records are never compensated.
		if first == len(j.Keys) && start == len(j.Pending) && !j.dirty {
			return previous, cause
		}
		added := profile.Data{Profiles: previous.Profiles, Retired: j.Pending[start:]}
		pending := cleanup(added, store)
		j.Pending = j.Pending[:start]
		previous.Retired = slices.Clone(previous.Retired)
		for _, v := range pending {
			queueRetirement(&previous, v)
		}
		if len(pending) > 0 {
			j.Pending = append(j.Pending, pending...)
			if err := previous.Save(dir); err != nil {
				cause = errors.Join(cause, err)
			}
		}
		remaining := slices.DeleteFunc(j.Keys[first:], func(k managedKey) bool {
			if err := k.Check(root, true, k.State == writingKey); err != nil {
				cause = errors.Join(cause, err)
				return false
			}
			return true
		})
		j.Keys = j.Keys[:first+len(remaining)]
		j.dirty = true
		return previous, errors.Join(cause, j.flush(dir))
	}
	d.Profiles = slices.Clone(d.Profiles)
	var required []managedkeys.Record
	for i, p := range d.Profiles {
		if raw, ok := req.keys[p.ID]; ok {
			if err := ctx.Err(); err != nil {
				return rollback(err)
			}
			key, err := j.stage(dir, root, raw)
			if err != nil {
				return rollback(err)
			}
			d.Profiles[i].KeyPath = key.Path(root)
			if !slices.Contains(required, key) {
				required = append(required, key)
			}
		}
	}
	if err := j.flush(dir); err != nil {
		return rollback(err)
	}
	// Reconcile only once all final paths are known, including the jump.
	d = d.Reconcile()
	for i, p := range d.Profiles {
		secret, ok := req.secrets[p.ID]
		if !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return rollback(err)
		}
		binding := d.Binding(p)
		ref, err := j.put(ctx, dir, store, p.ID, binding, secret)
		if err != nil {
			return rollback(err)
		}
		d = retire(d, p)
		d.Profiles[i].CredentialRef, d.Profiles[i].Binding = ref, binding
	}
	for _, p := range previous.Profiles {
		if p.CredentialRef != "" {
			queueRetirement(&d, profile.Retired{ID: p.ID, Binding: p.Binding, Ref: p.CredentialRef})
		}
	}
	if err := managedkeys.Publish(root, required, publish); err != nil {
		return rollback(err)
	}
	return d, nil
}
