package main

import (
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/profile"
)

type importApprovals struct {
	listeners, keySources string
}

func (confirmed importApprovals) covers(required importApprovals) bool {
	return (required.keySources == "" || required.keySources == confirmed.keySources) &&
		(required.listeners == "" || required.listeners == confirmed.listeners)
}

func approvals(plan profile.ImportPlan, base profile.Data, keys map[string][]byte) importApprovals {
	var public []string
	for _, rule := range plan.Data.Mappings {
		if !net.ParseIP(rule.ListenIP).IsLoopback() && !slices.Contains(base.Mappings, rule) {
			public = append(public, rule.Listen())
		}
	}
	slices.Sort(public)
	// Preview and commit allocate different local IDs. Bind consent to the
	// effective source profiles, even when several share one key file.
	var sources []string
	for src, id := range plan.IDs {
		if _, ok := keys[id]; ok {
			sources = append(sources, strconv.Quote(src))
		}
	}
	slices.Sort(sources)
	return importApprovals{listeners: strings.Join(public, ", "), keySources: strings.Join(sources, ",")}
}

type importView struct {
	required                                     *ui.Signal[importApprovals]
	expose                                       *ui.Signal[bool]
	src                                          importSource
	previewBusy                                  bool
	pendingPreview                               func()
	checked                                      map[string]*ui.Signal[bool]
	localKeys                                    *ui.Signal[*xshellKeys]
	pickingKeys                                  *ui.Signal[bool]
	keyWarning                                   *ui.Signal[string]
	prefix                                       *ui.Signal[string]
	flat, replaceSecrets, configOnly, keyConsent *ui.Signal[bool]
}

func newImportView(src importSource) *importView {
	prefix := src.sessionSource()
	v := &importView{
		required: ui.NewSignal(importApprovals{}), expose: ui.NewSignal(false),
		src: src, checked: map[string]*ui.Signal[bool]{},
		localKeys: ui.NewSignal[*xshellKeys](nil), pickingKeys: ui.NewSignal(false), keyWarning: ui.NewSignal(""),
		prefix: ui.NewSignal(prefix), flat: ui.NewSignal(false),
		replaceSecrets: ui.NewSignal(false), configOnly: ui.NewSignal(false), keyConsent: ui.NewSignal(false),
	}
	for _, p := range src.Backup.Profiles {
		v.checked[p.ID] = ui.NewSignal(true)
	}
	return v
}

type importSelection struct {
	backup profile.Backup
	ids    map[string]bool
	prefix string
	flat   bool
}

func (v *importView) snapshot() importSelection {
	b := v.src.Backup
	if keys := v.localKeys.Peek(); keys != nil {
		b.Profiles = slices.Clone(b.Profiles)
		for i, p := range b.Profiles {
			if choice := keys.byID[p.ID]; choice != nil {
				b.Profiles[i].KeyPath = choice.Peek()
			}
		}
	}
	ids := map[string]bool{}
	for id := range b.References {
		ids[id] = true
	}
	for id, c := range v.checked {
		if c.Peek() {
			ids[id] = true
		}
	}
	return importSelection{backup: b, ids: ids, prefix: v.prefix.Peek(), flat: v.flat.Peek()}
}

func (sel importSelection) selection() (profile.Backup, error) {
	next, _, err := sel.backup.Subset(sel.ids, sel.prefix, sel.flat)
	return next, err
}

type importCredentials struct {
	localKeyIDs   map[string]string
	confirmed     importApprovals
	auth          map[string]archive.Secret
	keys          map[string][]byte
	replace       bool
	hasAuth       bool
	total, failed int
	xshell        bool
	tabby         *tabbyPreview
}

func (v *importView) request() importCredentials {
	r := importCredentials{xshell: v.src.xshell, tabby: v.src.tabby, failed: len(v.src.failed), replace: v.replaceSecrets.Peek()}
	if keys := v.localKeys.Peek(); keys != nil {
		r.localKeyIDs = keys.digests
	}
	r.total = len(v.checked)
	if v.expose.Peek() {
		r.confirmed.listeners = v.required.Peek().listeners
	}
	if v.keyConsent.Peek() {
		r.confirmed.keySources = v.required.Peek().keySources
	}
	r.hasAuth = len(v.src.Auth) > 0
	if r.hasAuth && !v.configOnly.Peek() {
		// Subset adds unchecked jump hosts to keep routes intact. Only a
		// checked source row authorizes restoring its authentication data.
		r.auth = make(map[string]archive.Secret)
		r.keys = make(map[string][]byte)
		for id, auth := range v.src.Auth {
			if checked := v.checked[id]; checked == nil || !checked.Peek() {
				continue
			}
			r.auth[id] = auth
			if auth.KeyID != "" {
				r.keys[auth.KeyID] = v.src.Keys[auth.KeyID]
			}
		}
	}
	return r
}

// Reuse a previously confirmed Direct login only for an exact session
// overwrite. Turning it back into a draft would retire the vault binding,
// including bindings of other profiles that use this one as a jump.
func (r importCredentials) plan(b profile.Backup, base profile.Data, mode profile.DuplicatePolicy) (profile.ImportPlan, error) {
	if r.tabby != nil && mode == profile.Skip {
		return tabbySkip(b, base)
	}
	if (r.xshell || r.tabby != nil) && mode == profile.Overwrite {
		existing := make(map[[2]string]profile.Profile)
		for _, p := range base.Profiles {
			existing[[2]string{p.Group, p.Name}] = p
		}
		b.Profiles = slices.Clone(b.Profiles)
		for i, p := range b.Profiles {
			old, ok := existing[[2]string{p.Group, p.Name}]
			if !ok || p.Auth != "pending" || p.RoutePending || p.JumpID != "" || old.JumpID != "" ||
				p.AuthHint != old.Method() || (p.AuthHint != "password" && p.AuthHint != "key") {
				continue
			}
			candidate := profile.Profile{ID: old.ID, Host: p.Host, Port: p.Port, User: p.User,
				Auth: p.AuthHint, KeyPath: p.KeyPath, AgentFingerprint: p.AgentFingerprint}
			if base.Binding(candidate) == base.Binding(old) {
				b.Profiles[i].Auth, b.Profiles[i].AuthHint = p.AuthHint, ""
			}
		}
	}
	plan, err := b.Plan(base, mode)
	if err == nil && r.tabby != nil && mode == profile.Overwrite {
		// Tabby supplies paths only. Groups synthesized by Plan have no
		// fold state to restore over the local connection tree.
		folded := make(map[string]bool, len(base.Groups))
		for _, g := range base.Groups {
			folded[g.Path] = g.Folded
		}
		for i, g := range plan.Data.Groups {
			if state, exists := folded[g.Path]; exists {
				plan.Data.Groups[i].Folded = state
			}
		}
	}
	return plan, err
}

func (r importCredentials) resolve(plan profile.ImportPlan, base profile.Data) (map[string]string, map[string][]byte) {
	secrets := map[string]string{}
	keys := map[string][]byte{}
	for src, auth := range r.auth {
		id := plan.IDs[src]
		if _, old := base.Find(id); id == "" || plan.Skipped[src] || old && !r.replace {
			continue
		}
		if auth.KeyID != "" {
			keys[id] = r.keys[auth.KeyID]
		}
		if auth.Password != "" {
			secrets[id] = auth.Password
		}
		if auth.Passphrase != "" {
			secrets[id] = auth.Passphrase
		}
	}
	return secrets, keys
}

// The final vault and file names are generated by the writer. Mark those
// endpoints changed for the same live-route checks as any profile edit.
func guardRestore(d profile.Data, secrets map[string]string, keys map[string][]byte) profile.Data {
	d.Profiles = slices.Clone(d.Profiles)
	for i, p := range d.Profiles {
		if secrets[p.ID] != "" || keys[p.ID] != nil {
			d.Profiles[i].CredentialRef += "\x00"
		}
	}
	return d
}

func sameImportBase(a, b profile.Data) bool {
	return slices.Equal(a.Profiles, b.Profiles) && slices.Equal(a.Groups, b.Groups) && slices.Equal(a.Mappings, b.Mappings) && reflect.DeepEqual(a.Settings, b.Settings)
}
