// Package sshconfig reads the user's OpenSSH client configuration into the
// same profile shape used by saved connections. The returned profiles are
// in-memory only: callers must never persist them as user configuration.
package sshconfig

import (
	"bufio"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jacketzc/Hoptern/internal/profile"
)

// Group is the literal tree label for the generated, read-only group.
const Group = "~/.ssh/config"

// IDPrefix keeps generated identities distinct from saved profile IDs.
const IDPrefix = "sshconfig:"

type block struct {
	patterns []string
	values   map[string]string
	forwards []Forward
}

type entry struct {
	profile profile.Profile
	jump    string
}

// Path returns ~/.ssh/config using the current user's home directory.
func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ssh", "config"), nil
}

// Load reads and expands path. A missing file is an empty configuration, not
// an error. Other read or parse errors are returned to the caller.
func Load(path string) ([]profile.Profile, error) {
	profiles, _, err := LoadWithForwards(path)
	return profiles, err
}

// LoadWithForwards also returns accumulated forwarding directives keyed by
// Host alias. Forward rules are in-memory and must never be persisted as
// saved profile mappings.
func LoadWithForwards(path string) ([]profile.Profile, map[string][]Forward, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	blocks, err := parse(string(b))
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	var aliases []string
	for _, v := range blocks {
		for _, pattern := range v.patterns {
			if pattern == "" || strings.HasPrefix(pattern, "!") || strings.ContainsAny(pattern, "*?[") {
				continue
			}
			if !seen[pattern] {
				seen[pattern] = true
				aliases = append(aliases, pattern)
			}
		}
	}
	entries := make([]entry, 0, len(aliases))
	forwards := make(map[string][]Forward, len(aliases))
	for _, alias := range aliases {
		values := resolve(alias, blocks)
		entries = append(entries, entry{profile: makeProfile(alias, values), jump: values["proxyjump"]})
		forwards[alias] = resolveForwards(alias, blocks)
	}
	// Keep the alias immutable. A ProxyJump user or port belongs to the
	// referring host, never to other routes through the same gateway.
	byName := make(map[string]entry, len(entries))
	uses := map[string]int{}
	for _, e := range entries {
		byName[e.profile.Name] = e
		alias, _, _ := parseJump(e.jump)
		uses[alias]++
	}
	var overrides []profile.Profile
	for i, e := range entries {
		alias, user, port := parseJump(e.jump)
		if alias == "" {
			continue
		}
		gateway, found := byName[alias]
		if !found {
			// Preserve the generated alias for a hop without its own Host.
			gateway.profile = makeProfile(alias, resolve(alias, blocks))
			if uses[alias] == 1 {
				applyJump(&gateway.profile, user, port)
			}
			byName[alias] = gateway
			entries = append(entries, gateway)
		}
		hop := gateway.profile
		applyJump(&hop, user, port)
		if alias != e.profile.Name && (hop != gateway.profile || gateway.jump != "") {
			// This private direct hop cannot itself follow a nested jump.
			hop.ID = jumpPrefix + e.profile.ID
			overrides = append(overrides, hop)
		}
		entries[i].profile.JumpID = hop.ID
	}
	result := make([]profile.Profile, 0, len(entries)+len(overrides))
	for _, e := range entries {
		result = append(result, e.profile)
	}
	result = append(result, overrides...)
	return result, forwards, nil
}

func applyJump(hop *profile.Profile, user string, port int) {
	if user != "" {
		hop.User = user
	}
	if port > 0 {
		hop.Port = port
	}
}

const jumpPrefix = "sshconfig-jump:"

// IsJumpOverride identifies route-only profiles returned by LoadWithForwards.
// They participate in jump resolution but never in tree or forwarding rows.
func IsJumpOverride(id string) bool { return strings.HasPrefix(id, jumpPrefix) }

// ID maps a Host alias to the stable identity used by its virtual profile.
func ID(alias string) string { return IDPrefix + alias }

func parse(text string) ([]block, error) {
	var blocks []block
	var current *block
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	prevComment := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "#") {
			prevComment = strings.TrimSpace(strings.TrimPrefix(line, "#"))
			continue
		}
		if line == "" {
			prevComment = ""
			continue
		}
		// Only a comment on the single immediately preceding physical line
		// applies to the directive; any directive clears it after use.
		comment := prevComment
		prevComment = ""
		if i := strings.IndexByte(line, '#'); i > 0 && (line[i-1] == ' ' || line[i-1] == '\t') {
			line = strings.TrimSpace(line[:i])
		}
		if line == "" {
			continue
		}
		// OpenSSH permits a single optional '=' between keyword and value.
		// Split only the keyword so '=' inside a value stays intact.
		key, value := line, ""
		if i := strings.IndexAny(line, " \t="); i >= 0 {
			key = line[:i]
			value = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line[i:]), "="))
		}
		key = strings.ToLower(key)
		if key == "match" {
			// Unsupported conditions never extend the preceding Host.
			current = nil
			continue
		}
		if key == "host" {
			if value == "" {
				continue
			}
			blocks = append(blocks, block{patterns: strings.Fields(value), values: map[string]string{}})
			current = &blocks[len(blocks)-1]
			continue
		}
		if current == nil || value == "" {
			continue
		}
		if f, ok := parseForward(key, value); ok {
			f.Comment = comment
			current.forwards = append(current.forwards, f)
			continue
		}
		// OpenSSH keeps the first value obtained for each keyword.
		if _, ok := current.values[key]; !ok {
			current.values[key] = value
		}
	}
	return blocks, scanner.Err()
}

func resolve(alias string, blocks []block) map[string]string {
	result := map[string]string{}
	for _, b := range blocks {
		if !matches(b.patterns, alias) {
			continue
		}
		for k, v := range b.values {
			if _, ok := result[k]; !ok {
				result[k] = v
			}
		}
	}
	return result
}

func matches(patterns []string, alias string) bool {
	name := strings.ToLower(alias)
	matched, excluded := false, false
	for _, raw := range patterns {
		neg := strings.HasPrefix(raw, "!")
		// OpenSSH host patterns are matched case-insensitively.
		pattern := strings.ToLower(strings.TrimPrefix(raw, "!"))
		if pattern == "" {
			continue
		}
		ok := glob(pattern, name)
		if neg {
			if ok {
				excluded = true
			}
		} else if ok {
			matched = true
		}
	}
	return matched && !excluded
}

func glob(pattern, name string) bool {
	var b strings.Builder
	b.WriteByte('^')
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteByte('.')
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteByte('$')
	re, err := regexp.Compile(b.String())
	return err == nil && re.MatchString(name)
}

func makeProfile(alias string, values map[string]string) profile.Profile {
	p := profile.Profile{ID: ID(alias), Name: alias, Group: Group, Host: alias, Port: 22}
	home, _ := os.UserHomeDir()
	if v := values["hostname"]; strings.TrimSpace(v) != "" {
		p.Host = strings.TrimSpace(v)
	}
	if v := values["port"]; v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
			p.Port = n
		}
	}
	if v := values["user"]; strings.TrimSpace(v) != "" {
		p.User = strings.TrimSpace(v)
	}
	if v := values["identityfile"]; strings.TrimSpace(v) != "" {
		path := expand(strings.TrimSpace(v), home, p.Host, p.User)
		if filepath.IsAbs(path) {
			p.KeyPath = path
		}
	}
	if v := values["connecttimeout"]; v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			p.Timeout = n
		}
	}
	if v := values["serveraliveinterval"]; v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			p.Keepalive = n
		}
	}
	if p.User == "" {
		p.User = currentUser()
	}
	return p
}

func parseJump(value string) (alias, user string, port int) {
	// Resolve the first value before interpreting "none", so a later
	// wildcard default cannot re-enable a disabled jump.
	if strings.EqualFold(value, "none") {
		return "", "", 0
	}
	first := strings.TrimSpace(strings.Split(value, ",")[0])
	if i := strings.LastIndex(first, "@"); i >= 0 {
		user, first = first[:i], first[i+1:]
	}
	if strings.HasPrefix(first, "[") {
		if h, p, err := net.SplitHostPort(first); err == nil {
			alias = h
			port, _ = strconv.Atoi(p)
		} else {
			alias = strings.Trim(first, "[]")
		}
		return
	}
	if i := strings.LastIndexByte(first, ':'); i >= 0 {
		alias = first[:i]
		port, _ = strconv.Atoi(first[i+1:])
		return
	}
	alias = first
	return
}

func expand(value, home, host, user string) string {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] != '%' || i+1 >= len(value) {
			b.WriteByte(value[i])
			continue
		}
		switch value[i+1] {
		case '%':
			b.WriteByte('%')
		case 'd':
			b.WriteString(home)
		case 'h':
			b.WriteString(host)
		case 'u':
			b.WriteString(user)
		default:
			b.WriteByte(value[i])
			continue
		}
		i++
	}
	out := b.String()
	if out == "~" {
		return home
	}
	if strings.HasPrefix(out, "~/") || strings.HasPrefix(out, "~\\") {
		return filepath.Join(home, out[2:])
	}
	return out
}

func currentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Base(home)
	}
	return ""
}
