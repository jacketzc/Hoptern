package main

import (
	"maps"
	"net"
	"reflect"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// Xshell IDs are locally generated. The route override is never a profile ID.
const directImport = ":direct:"

type importApprovals struct {
	listeners string
	keys      bool
}

func approvals(plan profile.ImportPlan, base profile.Data, keys map[string][]byte) importApprovals {
	var public []string
	for _, rule := range plan.Data.Mappings {
		if !net.ParseIP(rule.ListenIP).IsLoopback() && !slices.Contains(base.Mappings, rule) {
			public = append(public, rule.Listen())
		}
	}
	slices.Sort(public)
	return importApprovals{listeners: strings.Join(public, ", "), keys: len(keys) > 0}
}

type importView struct {
	required                                     *ui.Signal[importApprovals]
	expose                                       *ui.Signal[bool]
	src                                          importSource
	previewBusy                                  bool
	pendingPreview                               func()
	checked, batch                               map[string]*ui.Signal[bool]
	prefix                                       *ui.Signal[string]
	flat, replaceSecrets, configOnly, keyConsent *ui.Signal[bool]
	revision                                     *ui.Signal[int]
	user, method, secret, key, jump              *ui.Signal[string]
}

func newImportView(src importSource) *importView {
	prefix := ""
	if src.xshell {
		prefix = "Xshell"
	}
	v := &importView{
		required: ui.NewSignal(importApprovals{}), expose: ui.NewSignal(false),
		src: src, checked: map[string]*ui.Signal[bool]{}, batch: map[string]*ui.Signal[bool]{},
		prefix: ui.NewSignal(prefix), flat: ui.NewSignal(false), revision: ui.NewSignal(0),
		replaceSecrets: ui.NewSignal(false), configOnly: ui.NewSignal(false), keyConsent: ui.NewSignal(false),
		user: ui.NewSignal(""), method: ui.NewSignal(""), secret: ui.NewSignal(""), key: ui.NewSignal(""), jump: ui.NewSignal(""),
	}
	for _, p := range src.Backup.Profiles {
		v.checked[p.ID] = ui.NewSignal(true)
		v.batch[p.ID] = ui.NewSignal(false)
	}
	return v
}

// Xshell rows may lack required fields. Project only the chosen records
// before invoking the strict Hoptern decoder and dependency resolver.
type importSelection struct {
	backup  profile.Backup
	ids     map[string]bool
	prefix  string
	flat    bool
	invalid bool
}

func (v *importView) snapshot() importSelection {
	b := v.src.Backup
	ids := map[string]bool{}
	for id := range b.References {
		ids[id] = true
	}
	for id, c := range v.checked {
		if c.Peek() {
			ids[id] = true
		}
	}
	if v.src.xshell {
		for _, p := range b.Profiles {
			if ids[p.ID] && p.JumpID != "" {
				ids[p.JumpID] = true
			}
		}
		b.Profiles = nil
		for _, p := range v.src.Backup.Profiles {
			if !ids[p.ID] {
				continue
			}
			if v.src.routes[p.ID] || strings.TrimSpace(p.User) == "" {
				return importSelection{invalid: true}
			}
			b.Profiles = append(b.Profiles, p)
		}
	}
	return importSelection{backup: b, ids: ids, prefix: v.prefix.Peek(), flat: v.flat.Peek()}
}

func (sel importSelection) selection() (profile.Backup, error) {
	if sel.invalid {
		return profile.Backup{}, profile.Invalid
	}
	next, _, err := sel.backup.Subset(sel.ids, sel.prefix, sel.flat)
	return next, err
}

func (v *importView) editBatch() error {
	auth, jump := v.method.Peek(), v.jump.Peek()
	key := v.key.Peek()
	user := strings.TrimSpace(v.user.Peek())
	if auth == "key" && (key == "" || !(backupPath{name: key}).exists()) {
		return profile.Invalid
	}
	count := 0
	for id, c := range v.batch {
		if c.Peek() {
			if jump == id {
				return profile.Invalid
			}
			count++
		}
	}
	if count == 0 {
		return profile.Invalid
	}
	changed := map[string]bool{}
	for i := range v.src.Backup.Profiles {
		p := &v.src.Backup.Profiles[i]
		if !v.batch[p.ID].Peek() {
			continue
		}
		if user != "" && user != p.User {
			changed[p.ID] = true
			p.User = user
			delete(v.src.Auth, p.ID)
		}
		if jump != "" && jump != p.JumpID {
			changed[p.ID] = true
			p.JumpID = jump
			if jump == directImport {
				p.JumpID = ""
			}
			delete(v.src.routes, p.ID)
			delete(v.src.Auth, p.ID)
		}
		if auth != "" {
			changed[p.ID] = true
			p.Auth, p.KeyPath = auth, ""
			delete(v.src.Auth, p.ID)
			if auth == "key" {
				p.KeyPath = key
			}
			if secret := v.secret.Peek(); secret != "" {
				switch auth {
				case "key":
					v.src.Auth[p.ID] = archive.Secret{Passphrase: secret}
				case "password":
					v.src.Auth[p.ID] = archive.Secret{Password: secret}
				}
			}
		}
	}
	for _, p := range v.src.Backup.Profiles {
		supplied := v.batch[p.ID].Peek() && v.secret.Peek() != "" && (auth == "password" || auth == "key")
		if changed[p.JumpID] && !supplied {
			delete(v.src.Auth, p.ID)
		}
	}
	v.secret.Set("")
	v.jump.Set("")
	v.user.Set("")
	v.method.Set("")
	v.key.Set("")
	for _, c := range v.batch {
		c.Set(false)
	}
	bump(v.revision)
	return nil
}

type importCredentials struct {
	confirmed     importApprovals
	auth          map[string]archive.Secret
	keys          map[string][]byte
	replace       bool
	total, failed int
}

func (v *importView) request() importCredentials {
	r := importCredentials{failed: len(v.src.failed), replace: v.replaceSecrets.Peek()}
	r.total = len(v.checked)
	if v.expose.Peek() {
		r.confirmed.listeners = v.required.Peek().listeners
	}
	r.confirmed.keys = v.keyConsent.Peek()
	if !v.configOnly.Peek() {
		r.auth = maps.Clone(v.src.Auth)
		r.keys = v.src.Keys
	}
	return r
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
