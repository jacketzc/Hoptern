package remote

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

// Endpoint is a comparable snapshot of one SSH hop. CredentialRef is an
// opaque versioned reference, never the password or passphrase itself.
// Timeout and Keepalive are seconds. Zero means 15 seconds for setup and
// no keepalive. Empty algorithm groups inherit secure library preferences.
type Endpoint struct {
	ID, Host, User, KeyPath, Auth, AgentFingerprint, CredentialRef string
	Port, Timeout, Keepalive                                       int
	Algorithms                                                     [5]string
	Legacy                                                         bool
}

// Target keeps the original fields available to callers using keyed literals.
// A jump has its own policy and credentials and cannot itself specify a jump.
type Target struct {
	ID, Host, User, KeyPath               string
	Port                                  int
	Auth, AgentFingerprint, CredentialRef string
	Timeout, Keepalive                    int
	Algorithms                            [5]string
	Legacy                                bool
	Jump                                  Endpoint
}

func (t Target) endpoint() Endpoint {
	return Endpoint{
		ID: t.ID, Host: t.Host, User: t.User, KeyPath: t.KeyPath, Port: t.Port,
		Auth: t.Auth, AgentFingerprint: t.AgentFingerprint, CredentialRef: t.CredentialRef,
		Timeout: t.Timeout, Keepalive: t.Keepalive, Algorithms: t.Algorithms, Legacy: t.Legacy,
	}
}

func (e Endpoint) address() string { return net.JoinHostPort(e.Host, strconv.Itoa(e.Port)) }

func (e Endpoint) timeout() time.Duration {
	if e.Timeout == 0 {
		return 15 * time.Second
	}
	return time.Duration(e.Timeout) * time.Second
}

func (e Endpoint) method() string {
	if e.Auth != "" {
		return e.Auth
	}
	if e.KeyPath != "" {
		return "key"
	}
	return "password"
}

func groups(a ssh.Algorithms) [5][]string {
	return [5][]string{a.KeyExchanges, a.Ciphers, a.MACs, a.HostKeys, a.PublicKeyAuths}
}

// Options returns independent lists in KEX, cipher, MAC, host key and
// user signature order. Only raw host keys can be pinned in known_hosts.
func Options(legacy bool) [5][]string {
	lists := groups(ssh.SupportedAlgorithms())
	if legacy {
		for i, more := range groups(ssh.InsecureAlgorithms()) {
			lists[i] = append(lists[i], more...)
		}
	}
	lists[3] = slices.DeleteFunc(lists[3], func(name string) bool {
		return strings.Contains(name, "-cert-")
	})
	return lists
}

func (e Endpoint) policy() ([5][]string, error) {
	allowed := Options(e.Legacy)
	// Opting in makes legacy algorithms selectable, never implicit.
	lists := Options(false)
	for i, raw := range e.Algorithms {
		if raw != "" {
			lists[i] = strings.Split(raw, ",")
			for j, name := range lists[i] {
				name = strings.TrimSpace(name)
				if !slices.Contains(allowed[i], name) || slices.Contains(lists[i][:j], name) {
					group := [...]string{"KEX", "cipher", "MAC", "host key", "public key signature"}[i]
					return lists, fmt.Errorf("invalid or disabled SSH %s algorithm", group)
				}
				lists[i][j] = name
			}
		}
		if len(lists[i]) == 0 {
			return lists, errors.New("empty SSH algorithm list")
		}
	}
	return lists, nil
}

func validSize(cols, rows int) bool {
	return cols > 0 && rows > 0 && cols <= 65535 && rows <= 65535
}

func (e Endpoint) validate() error {
	// Hosts are written as literal OpenSSH known_hosts entries.
	if e.User == "" || e.Host == "" || e.Port < 1 || e.Port > 65535 ||
		strings.ContainsAny(e.Host, "[]*?!,|@#") ||
		strings.IndexFunc(e.Host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 ||
		strings.IndexFunc(e.User, unicode.IsControl) >= 0 {
		return errors.New("invalid SSH target")
	}
	if strings.Contains(e.Host, ":") {
		if _, err := netip.ParseAddr(e.Host); err != nil {
			return errors.New("invalid SSH host address")
		}
	}
	const maxSeconds = (1<<63 - 1) / int64(time.Second)
	if e.Timeout < 0 || e.Keepalive < 0 || int64(e.Timeout) > maxSeconds || int64(e.Keepalive) > maxSeconds {
		return errors.New("invalid SSH timeout or keepalive")
	}
	switch e.method() {
	case "key":
		if !filepath.IsAbs(e.KeyPath) {
			return errors.New("SSH private key path required")
		}
	case "password", "interactive", "agent":
	default:
		return errors.New("invalid SSH authentication method")
	}
	_, err := e.policy()
	return err
}

// Validate checks settings without network, credential or filesystem access.
// An unsaved test target need not have an ID. Reserve requires one.
func Validate(t Target) error {
	if t.Jump.ID != "" {
		if t.Jump.ID == t.ID {
			return errors.New("SSH target cannot jump through itself")
		}
		if err := t.Jump.validate(); err != nil {
			return fmt.Errorf("SSH jump: %w", err)
		}
	}
	return t.endpoint().validate()
}
