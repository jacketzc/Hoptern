package sshconfig

import (
	"net"
	"strconv"
	"strings"

	"github.com/jacketzc/Hoptern/internal/profile"
)

// Forward is one accumulated port-forwarding directive from ~/.ssh/config.
// ListenIP is always a literal IP so the result can be checked by
// profile.Mapping.Valid without a DNS lookup.
type Forward struct {
	Kind, ListenIP, Host string
	Port, TargetPort     int
	// Comment is the text of a # comment on the single physical line
	// immediately above the directive, without the leading '#'.
	Comment string
}

// parseForward decodes OpenSSH LocalForward, RemoteForward and DynamicForward
// lines. Unix-domain socket forwards and invalid values are ignored.
func parseForward(keyword, value string) (Forward, bool) {
	keyword = strings.ToLower(keyword)
	fields := strings.Fields(value)
	switch keyword {
	case "dynamicforward":
		if len(fields) != 1 {
			return Forward{}, false
		}
		ip, port, ok := parseListen(fields[0])
		if !ok {
			return Forward{}, false
		}
		return Forward{Kind: profile.SOCKS, ListenIP: ip, Port: port}, true
	case "localforward", "remoteforward":
		if len(fields) != 2 {
			return Forward{}, false
		}
		ip, port, ok := parseListen(fields[0])
		if !ok {
			return Forward{}, false
		}
		host, target, ok := parseTarget(fields[1])
		if !ok {
			return Forward{}, false
		}
		kind := profile.Local
		if keyword == "remoteforward" {
			kind = profile.Remote
		}
		return Forward{Kind: kind, ListenIP: ip, Port: port, Host: host, TargetPort: target}, true
	}
	return Forward{}, false
}

func parseListen(raw string) (string, int, bool) {
	host, portText := "", raw
	if strings.Contains(raw, ":") {
		var err error
		host, portText, err = net.SplitHostPort(raw)
		if err != nil {
			return "", 0, false
		}
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, false
	}
	switch strings.ToLower(host) {
	case "", "localhost":
		return "127.0.0.1", port, true
	case "*":
		return "0.0.0.0", port, true
	}
	if net.ParseIP(host) == nil {
		return "", 0, false
	}
	return host, port, true
}

func parseTarget(raw string) (string, int, bool) {
	host, portText, err := net.SplitHostPort(raw)
	if err != nil || host == "" {
		return "", 0, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, false
	}
	if strings.ContainsAny(host, "@/\\?#[]%,*!|") {
		return "", 0, false
	}
	return host, port, true
}

// resolveForwards accumulates forwarding rules in file order across every
// matching Host block, unlike scalar keywords which keep the first value.
func resolveForwards(alias string, blocks []block) []Forward {
	var out []Forward
	for _, b := range blocks {
		if !matches(b.patterns, alias) {
			continue
		}
		out = append(out, b.forwards...)
	}
	return out
}

// ForwardName builds a readable label for the generated read-only mapping.
// A non-empty preceding-line comment takes precedence over the generated label.
func ForwardName(f Forward) string {
	if f.Comment != "" {
		return f.Comment
	}
	switch f.Kind {
	case profile.SOCKS:
		return "SOCKS5 " + net.JoinHostPort(f.ListenIP, strconv.Itoa(f.Port))
	default:
		return kindLabel(f.Kind) + " " + net.JoinHostPort(f.ListenIP, strconv.Itoa(f.Port)) + " → " +
			net.JoinHostPort(f.Host, strconv.Itoa(f.TargetPort))
	}
}

func kindLabel(kind string) string {
	switch kind {
	case profile.Local:
		return "Local"
	case profile.Remote:
		return "Remote"
	default:
		return "SOCKS5"
	}
}
