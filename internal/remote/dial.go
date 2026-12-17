package remote

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

var errNegotiation = errors.New("SSH algorithm negotiation failed")

func validSize(cols, rows int) bool {
	return cols > 0 && rows > 0 && cols <= 65535 && rows <= 65535
}

func validate(t Target, cols, rows int) error {
	// Hostnames are also written as literal OpenSSH known_hosts entries.
	if t.ID == "" || t.User == "" || t.Host == "" || t.Port < 1 || t.Port > 65535 ||
		strings.ContainsAny(t.Host, "[]*?!,|@#") ||
		strings.IndexFunc(t.Host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return errors.New("invalid SSH target")
	}
	if !validSize(cols, rows) {
		return errors.New("invalid terminal size")
	}
	return nil
}

func auth(path, secret string) (ssh.AuthMethod, error) {
	if path == "" {
		return ssh.Password(secret), nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read SSH private key")
	}
	defer clear(data)
	signer, err := ssh.ParsePrivateKey(data)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) && secret != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(secret))
	}
	if err != nil {
		return nil, errors.New("invalid SSH private key or passphrase")
	}
	kind := signer.PublicKey().Type()
	if kind == ssh.KeyAlgoRSA {
		rsa, ok := signer.(ssh.AlgorithmSigner)
		if !ok {
			return nil, errors.New("unsupported RSA signer")
		}
		signer, err = ssh.NewSignerWithAlgorithms(rsa, []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256})
		if err != nil {
			return nil, errors.New("unsupported RSA signature algorithms")
		}
	} else if !slices.Contains(ssh.SupportedAlgorithms().PublicKeyAuths, kind) {
		return nil, errors.New("unsupported SSH private key type")
	}
	return ssh.PublicKeys(signer), nil
}

func dial(ctx context.Context, dir string, t Target, secret string, confirm func(context.Context, string, string) bool) (*ssh.Client, error) {
	// The private known_hosts file pins raw keys and has no CA trust model.
	// Keep the library's secure preference order. An empty list would enable
	// its defaults, including certificates, so fail closed in that case.
	algs := ssh.SupportedAlgorithms()
	rawKeys := []string{
		ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512,
		ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoED25519,
	}
	algs.HostKeys = slices.DeleteFunc(algs.HostKeys, func(name string) bool {
		return !slices.Contains(rawKeys, name)
	})
	if len(algs.HostKeys) == 0 {
		return nil, errors.New("no supported raw SSH host key algorithms")
	}
	method, err := auth(t.KeyPath, secret)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	dialer := net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, errors.New("cannot connect to SSH server")
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	cfg := &ssh.ClientConfig{
		Config:            ssh.Config{KeyExchanges: algs.KeyExchanges, Ciphers: algs.Ciphers, MACs: algs.MACs},
		HostKeyAlgorithms: algs.HostKeys,
		User:              t.User,
		Auth:              []ssh.AuthMethod{method},
		HostKeyCallback:   hostVerifier(ctx, dir, confirm),
	}
	c, channels, requests, err := ssh.NewClientConn(conn, addr, cfg)
	clear(cfg.Auth)
	if !stop() || ctx.Err() != nil {
		conn.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		// Server-supplied errors and disconnect messages may contain secrets.
		for _, e := range []error{errChanged, errUntrusted, errTrustFile} {
			if errors.Is(err, e) {
				return nil, e
			}
		}
		var mismatch *ssh.AlgorithmNegotiationError
		if errors.As(err, &mismatch) {
			return nil, errNegotiation
		}
		return nil, errors.New("SSH handshake or authentication failed")
	}
	return ssh.NewClient(c, channels, requests), nil
}
