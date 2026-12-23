package profile

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type Group struct {
	Path   string
	Folded bool
}
type Terminal struct {
	Family, Palette    string
	Points, LineHeight int
}
type Retired struct{ ID, Binding, Ref string }

func (d Data) Find(id string) (Profile, bool) {
	for _, p := range d.Profiles {
		if p.ID == id {
			return p, true
		}
	}
	return Profile{}, false
}

func (d Data) RecentSuccess(id string) Data {
	if _, ok := d.Find(id); !ok {
		return d
	}
	list := []string{id}
	for _, v := range d.Recent {
		if v != id && len(list) < 15 {
			list = append(list, v)
		}
	}
	d.Recent = list
	return d
}

func (d Data) AddGroup(path string) Data {
	prefix := ""
	for _, part := range strings.Split(path, "/") {
		if part == "" {
			continue
		}
		if prefix != "" {
			prefix += "/"
		}
		prefix += part
		if !slices.ContainsFunc(d.Groups, func(g Group) bool { return g.Path == prefix }) {
			d.Groups = append(slices.Clone(d.Groups), Group{Path: prefix})
		}
	}
	return d
}

func within(path, parent string) bool { return path == parent || strings.HasPrefix(path, parent+"/") }

func (d Data) MoveGroup(old, path string) (Data, error) {
	path = strings.Trim(path, " /")
	if old == "" || path == "" || strings.Contains(path, "//") || within(path, old) {
		return d, Invalid
	}
	found := false
	for _, g := range d.Groups {
		if g.Path == path {
			return d, Invalid
		}
		if g.Path == old {
			found = true
		}
	}
	if !found {
		return d, Invalid
	}
	if n := strings.LastIndexByte(path, '/'); n >= 0 {
		d = d.AddGroup(path[:n])
	}
	d.Groups = slices.Clone(d.Groups)
	d.Profiles = slices.Clone(d.Profiles)
	for i, g := range d.Groups {
		if within(g.Path, old) {
			d.Groups[i].Path = path + g.Path[len(old):]
		}
	}
	for i, p := range d.Profiles {
		if within(p.Group, old) {
			d.Profiles[i].Group = path + p.Group[len(old):]
		}
	}
	return d, nil
}

func (d Data) ValidJump(p Profile) bool {
	if p.JumpID == "" {
		return true
	}
	j, ok := d.Find(p.JumpID)
	if !ok || j.ID == p.ID || j.JumpID != "" {
		return false
	}
	for _, v := range d.Profiles {
		if v.JumpID == p.ID {
			return false
		}
	}
	return true
}

func (p Profile) Method() string {
	if p.Auth != "" {
		return p.Auth
	}
	if p.KeyPath != "" {
		return "key"
	}
	return "password"
}

// Binding contains only public identity metadata. Include the intermediate
// host so an edited jump cannot silently carry a saved secret to a new route.
func (d Data) Binding(p Profile) string {
	identity := func(v Profile) []any {
		return []any{v.ID, v.Host, v.Port, v.User, v.Method(), v.KeyPath, v.AgentFingerprint, v.JumpID}
	}
	j, _ := d.Find(p.JumpID)
	raw, _ := json.Marshal([]any{identity(p), identity(j)})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (d Data) Reconcile() Data {
	d.Profiles = slices.Clone(d.Profiles)
	d.Retired = slices.Clone(d.Retired)
	for i, p := range d.Profiles {
		if p.CredentialRef != "" && p.Binding != d.Binding(p) {
			d.Retired = append(d.Retired, Retired{p.ID, p.Binding, p.CredentialRef})
			d.Profiles[i].CredentialRef = ""
			d.Profiles[i].Binding = ""
		}
	}
	return d
}

func (d *Data) migrate() error {
	paths := map[string]bool{}
	for _, g := range d.Groups {
		if g.Path == "" || paths[g.Path] {
			return Invalid
		}
		paths[g.Path] = true
	}
	for i, p := range d.Profiles {
		if d.Version == 1 {
			p.Group = strings.Join(strings.FieldsFunc(p.Group, func(r rune) bool { return r == '/' }), "/")
			d.Profiles[i] = p
		}
		if !d.ValidJump(p) || p.Timeout < 0 || p.Keepalive < 0 {
			return Invalid
		}
		if p.Auth != "pending" && (p.RoutePending || p.AuthHint != "") || p.RoutePending && p.JumpID != "" {
			return Invalid
		}
		switch p.AuthHint {
		case "", "password", "agent", "interactive", "key":
		default:
			return Invalid
		}
		switch p.Method() {
		case "pending":
			// A draft can prefill an explicitly selected key in the editor.
			// Method remains pending until the user completes setup.
			if p.KeyPath != "" && p.AuthHint != "key" {
				return Invalid
			}
		case "password", "agent", "interactive":
			if p.KeyPath != "" {
				return Invalid
			}
		case "key":
			if p.KeyPath == "" {
				return Invalid
			}
		default:
			return Invalid
		}
		*d = d.AddGroup(p.Group)
	}
	d.Version = 2
	*d = d.Reconcile()
	return nil
}

func (d Data) Drop(p Profile) Data {
	if p.CredentialRef != "" {
		d.Retired = append(slices.Clone(d.Retired), Retired{p.ID, p.Binding, p.CredentialRef})
	}
	return d.With(p, true)
}
