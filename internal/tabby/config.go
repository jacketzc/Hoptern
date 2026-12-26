// Package tabby projects a Tabby configuration into offline SSH previews.
package tabby

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const Limit = 4 << 20
const maxRows = 4096

var (
	ErrEmpty     = errors.New("empty Tabby configuration")
	ErrEncrypted = errors.New("encrypted Tabby configuration")
	ErrInvalid   = errors.New("invalid or unsupported Tabby configuration")
)

// Record contains only public connection fields. Source IDs, proxy values,
// key paths, credentials and executable settings never leave this package.
type Record struct {
	Name, Group, Host, User, Auth string
	Port, KeyCount                int
	ReviewRoute                   bool
	Problem                       string
}

type object map[string]any

func (m object) field(key string) (string, bool) {
	if m[key] == nil {
		return "", true
	}
	s, ok := m[key].(string)
	if !ok || len(s) > 1024 || strings.ContainsFunc(s, unicode.IsControl) {
		return "", false
	}
	return strings.TrimSpace(s), true
}

// Tabby uses parentGroupId. Nonempty legacy references must agree with
// each other and the native ID so no ancestor's route is silently dropped.
func (m object) parentID() (string, bool) {
	var parent string
	for _, key := range []string{"parentGroupId", "parent", "parentId"} {
		id, ok := m.field(key)
		if !ok {
			return "", false
		}
		if id == "" {
			continue
		}
		if parent != "" && parent != id {
			return "", false
		}
		parent = id
	}
	return parent, true
}

func project(value any) ([]Record, error) {
	root, ok := value.(object)
	if !ok {
		return nil, ErrInvalid
	}
	if active(root["encrypted"]) || active(root["encryptedPart"]) || active(root["encryptedConfig"]) {
		return nil, ErrEncrypted
	}
	rows, ok := root["profiles"].([]any)
	if !ok || len(rows) > maxRows {
		if !ok && active(root["vault"]) {
			return nil, ErrEncrypted
		}
		return nil, ErrInvalid
	}
	groups, ok := root["groups"].([]any)
	if !ok && root["groups"] != nil || len(groups) > maxRows {
		return nil, ErrInvalid
	}
	index := make(map[string]group)
	for _, item := range groups {
		g, _ := item.(object)
		id, valid := g.field("id")
		if !valid || id == "" {
			continue
		}
		name, valid := g.field("name")
		parent, good := g.parentID()
		if _, exists := index[id]; exists || !valid || !good || name == "." || name == ".." || strings.Contains(name, "/") {
			index[id] = group{} // ambiguous or unusable reference
			continue
		}
		index[id] = group{name, parent, route(g)}
	}
	defaultRoute := route(object{"defaults": root["defaults"], "profileDefaults": root["profileDefaults"], "ssh": root["ssh"]})
	out := make([]Record, 0, len(rows))
	for _, item := range rows {
		m, _ := item.(object)
		out = append(out, session(m, index, defaultRoute))
	}
	return out, nil
}

type group struct {
	name, parent string
	review       bool
}

func session(m object, groups map[string]group, inherited bool) Record {
	kind, ok := m.field("type")
	if !ok || kind == "" {
		return Record{Problem: "malformed"}
	}
	if !strings.EqualFold(kind, "ssh") {
		return Record{Problem: "protocol"}
	}
	opts, _ := m["options"].(object)
	host, h := opts.field("host")
	user, u := opts.field("user")
	name, n := m.field("name")
	if !h || host == "" || !u || !n {
		return Record{Problem: "address"}
	}
	if name == "" {
		name = host
	}
	port := 22
	if opts["port"] != nil {
		s, ok := opts.field("port")
		number, err := strconv.ParseUint(s, 10, 16)
		if !ok || err != nil || number == 0 {
			return Record{Problem: "port"}
		}
		port = int(number)
	}
	id, valid := m.field("group")
	if !valid {
		return Record{Problem: "group"}
	}
	review := inherited || route(m)
	var names []string
	for id != "" {
		g := groups[id]
		if g.name == "" || len(names) >= 32 {
			return Record{Problem: "group"}
		}
		review = review || g.review
		names = append(names, g.name)
		id = g.parent
	}
	slices.Reverse(names)
	path := strings.Join(names, "/")
	if len(path) > 4000 {
		return Record{Problem: "group"}
	}
	auth, _ := opts.field("auth")
	switch strings.ToLower(auth) {
	case "password":
		auth = "password"
	case "publickey", "public-key", "privatekey", "key":
		auth = "key"
	case "agent", "ssh-agent":
		auth = "agent"
	case "keyboardinteractive", "keyboard-interactive", "interactive":
		auth = "interactive"
	default:
		auth = ""
	}
	keys, _ := opts["privateKeys"].([]any)
	return Record{Name: name, Host: host, Port: port, User: user, Auth: auth, Group: path,
		KeyCount: len(keys), ReviewRoute: review}
}

func active(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return strings.TrimSpace(v) != ""
	case object:
		return len(v) != 0
	case []any:
		return len(v) != 0
	}
	return true
}

// An unresolved foreign jump ID must never be interpreted as a local ID.
// Include group and global SSH defaults, even if a session omits the option.
func route(m object) bool {
	for key, value := range m {
		k := strings.ToLower(key)
		switch k {
		case "options", "defaults", "profiledefaults", "ssh":
			nested, _ := value.(object)
			if route(nested) {
				return true
			}
		default:
			if (strings.Contains(k, "proxy") || strings.Contains(k, "jump") ||
				strings.Contains(k, "socks") || strings.Contains(k, "bastion") || strings.Contains(k, "gateway")) && active(value) {
				return true
			}
		}
	}
	return false
}
