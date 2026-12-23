package xshell

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Accept UTF-8 with or without a BOM, and BOM-marked UTF-16. Do not
// substitute replacement characters in a host, account or route setting.
func decode(raw []byte) (string, bool) {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(raw, []byte{0xff, 0xfe}):
		order = binary.LittleEndian
	case bytes.HasPrefix(raw, []byte{0xfe, 0xff}):
		order = binary.BigEndian
	default:
		raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
		return string(raw), utf8.Valid(raw) && !bytes.ContainsRune(raw, 0)
	}
	if len(raw)%2 != 0 {
		return "", false
	}
	var text strings.Builder
	for i := 2; i < len(raw); i += 2 {
		r := rune(order.Uint16(raw[i:]))
		if utf16.IsSurrogate(r) {
			i += 2
			if i >= len(raw) {
				return "", false
			}
			r = utf16.DecodeRune(r, rune(order.Uint16(raw[i:])))
			if r == utf8.RuneError {
				return "", false
			}
		}
		if r == 0 {
			return "", false
		}
		text.WriteRune(r)
	}
	return text.String(), true
}

// Only these fields participate in the projection. Never collect a generic
// INI map: credentials, key paths, scripts and commands stay out of it.
func field(section, key string) string {
	switch section {
	case "sessioninfo", "session_info", "session":
		switch key {
		case "version", "name":
			return key
		}
	case "connection":
		switch key {
		case "protocol", "host", "port", "name", "version":
			return key
		case "timeout", "connecttimeout", "connectiontimeout":
			return "timeout"
		case "keepaliveinterval", "keepalive":
			return "interval"
		case "usekeepalive":
			return "enabled"
		}
	case "connection:keepalive":
		switch key {
		case "interval", "keepaliveinterval":
			return "interval"
		case "enabled", "usekeepalive", "enable", "keepalive":
			return "enabled"
		}
	}
	switch section {
	case "connection", "connection:authentication", "connection:ssh", "authentication":
		switch key {
		case "user", "username":
			return "user"
		case "auth", "authentication", "authmethod", "authenticationmethod", "method":
			return "method"
		}
	}
	return ""
}

func routeField(name string) bool {
	for _, word := range []string{"proxy", "jump", "gateway", "bastion", "socks", "firewall"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

func routeSetting(key, value string) bool {
	// A server or session can itself be named "off" or "0". Only interpret
	// disabled values for switches. Never look foreign IDs up locally.
	if value == "" {
		return false
	}
	switch key {
	case "useproxy", "enableproxy", "proxyenabled", "useproxyjump", "usejumphost", "enabled":
		switch strings.ToLower(value) {
		case "0", "false", "off", "none", "no":
			return false
		}
	}
	return true
}

// KeyLabel compares names without retaining a source path or session text.
// It does not identify or authenticate a cryptographic key.
type KeyLabel [sha256.Size]byte

func Label(name string) KeyLabel {
	return sha256.Sum256([]byte(strings.ToLower(name)))
}

type authFields struct {
	AuthEvidence
	label     KeyLabel
	seen      map[string]bool
	ambiguous bool
}

func (a *authFields) observe(key, value string, keys map[string]int) {
	if a.seen[key] {
		a.ambiguous = true
		if key == "userkey" {
			a.UserKey = a.UserKey || value != ""
			a.KeyUnresolved = a.UserKey
			a.KeyMatches = 0
			return
		}
	}
	a.seen[key] = true
	if value == "" {
		return
	}
	switch key {
	case "password":
		a.Password = true
	case "passphrase":
		a.Passphrase = true
	case "userkey":
		a.UserKey = true
		// The label can end in a dot even though the filename cannot.
		if len(value) > 4096 || value == "." || value == ".." || !validName(value+".pri") {
			a.ambiguous = true
			a.KeyUnresolved = true
			return
		}
		name := strings.ToLower(value)
		// A key label can itself end in ".pri". Count both possible
		// filenames so an ambiguous pair never becomes a unique match.
		a.KeyMatches = keys[name+".pri"]
		if strings.HasSuffix(name, ".pri") {
			a.KeyMatches += keys[name]
			// Without an archive entry the suffix may be part of a literal
			// label. Keep it distinct from the unsuffixed reference.
			if keys[name] == 1 && keys[name+".pri"] == 0 {
				name = strings.TrimSuffix(name, ".pri")
			}
		}
		if name != "" {
			a.label = Label(name)
		}
	}
}

// Presence is a hint for the editor, never permission to connect.
func (a authFields) hint() string {
	switch {
	case a.ambiguous:
		return ""
	case a.Password && !a.UserKey && !a.Passphrase:
		return "password"
	case a.UserKey && !a.Password && a.KeyMatches <= 1:
		return "key"
	}
	return ""
}

func (r *Record) parse(raw []byte, keys map[string]int) string {
	text, ok := decode(raw)
	if !ok {
		return "encoding"
	}
	values := make(map[string]string)
	fields := authFields{seen: make(map[string]bool)}
	section := ""
	route := false
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if strings.ContainsRune(line, '\r') {
			return "malformed"
		}
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if line[0] == '[' {
			if !strings.HasSuffix(line, "]") || len(line) < 3 {
				return "malformed"
			}
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			route = routeField(section)
			continue
		}
		key, value, found := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if !found || key == "" || section == "" {
			return "malformed"
		}
		value = strings.TrimSpace(value)
		if (section == "connection:authentication" || section == "authentication") &&
			(key == "password" || key == "passphrase" || key == "userkey") {
			fields.observe(key, value, keys)
			continue
		}
		if strings.Contains(key, "password") || strings.Contains(key, "passphrase") {
			continue
		}
		if (route || routeField(key)) && routeSetting(key, value) {
			r.HasRouteSettings = true
		}
		if k := field(section, key); k != "" {
			if _, duplicate := values[k]; duplicate {
				return "malformed"
			}
			// A substring could otherwise retain the complete source in memory.
			values[k] = strings.Clone(value)
		}
	}
	version := values["version"]
	if version == "" || len(version) > 32 {
		return "version"
	}
	for component := range strings.SplitSeq(version, ".") {
		if _, err := strconv.ParseUint(component, 10, 32); err != nil {
			return "version"
		}
	}
	r.Version = version
	major, _, _ := strings.Cut(version, ".")
	if major != "7" && major != "8" {
		return "version"
	}
	switch strings.ToLower(values["protocol"]) {
	case "ssh", "ssh2":
	default:
		return "protocol"
	}

	p := &r.Profile
	if name := values["name"]; name != "" {
		p.Name = name
	}
	if p.Name == "" || !validName(p.Name) {
		return "malformed"
	}
	if port, present := values["port"]; present {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return "port"
		}
		p.Port = int(n)
	}
	// Use Hoptern's normal address validation without inventing a login.
	// The preview ID was allocated independently of Prepare.
	p.Host, p.User = values["host"], values["user"]
	check := *p
	if check.User == "" {
		check.User = "placeholder"
	}
	if check.Prepare() != nil {
		return "address"
	}
	p.Host = check.Host
	for key, dest := range map[string]*int{"timeout": &p.Timeout, "interval": &p.Keepalive} {
		if value, present := values[key]; present {
			n, err := strconv.ParseUint(value, 10, 31)
			if err != nil {
				return "timing"
			}
			*dest = int(n)
		}
	}
	switch strings.ToLower(values["enabled"]) {
	case "0", "false", "off", "no":
		p.Keepalive = 0
	case "", "1", "true", "on", "yes":
	default:
		return "timing"
	}
	r.Evidence = fields.AuthEvidence
	// Numeric/vendor methods are ambiguous. Empty Auth would implicitly
	// select password in Profile.Method, so fail closed until resolved.
	switch strings.ToLower(values["method"]) {
	case "password":
		p.Auth = "password"
	case "agent", "ssh-agent":
		p.Auth = "agent"
	case "interactive", "keyboard-interactive":
		p.Auth = "interactive"
	case "key", "publickey", "public key", "privatekey", "private key":
		p.Auth, r.NeedsAuth = "key", true
	default:
		p.Auth, r.NeedsAuth = "pending", true
		if values["method"] == "" {
			p.AuthHint = fields.hint()
		}
	}
	if (p.Auth == "key" || p.AuthHint == "key") && !fields.ambiguous && fields.KeyMatches <= 1 {
		r.KeyLabel = fields.label
	}
	return ""
}
