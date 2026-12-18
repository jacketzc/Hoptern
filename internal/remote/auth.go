package remote

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"slices"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// Prompts are called only for a fresh connection. The bool identifies the
// jump host. The caller coordinates dialogs and should honor cancellation.
type Prompts struct {
	Secret    func(context.Context, Endpoint, bool) (string, error)
	Challenge func(context.Context, Endpoint, bool, string, string, []string, []bool) ([]string, error)
	Trust     func(context.Context, string, string) bool
}

var (
	errPrompt     = errors.New("SSH authentication input unavailable")
	errAgent      = errors.New("SSH agent unavailable or refused request")
	errIdentity   = errors.New("SSH agent identity unavailable")
	errSignature  = errors.New("no compatible SSH public key signature algorithm")
	errKey        = errors.New("cannot read SSH private key")
	errPassphrase = errors.New("invalid SSH private key or passphrase")
	errAuth       = errors.New("SSH authentication failed")
)

// Don't let a late dialog keep a handshake or another opener waiting.
// Neither the error text nor a late result may escape the prompt.
func prompt[T any](ctx context.Context, ask func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, context.Cause(ctx)
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := ask()
		done <- result{value, err}
	}()
	select {
	case <-ctx.Done():
		return zero, context.Cause(ctx)
	case r := <-done:
		switch {
		case ctx.Err() != nil:
			return zero, context.Cause(ctx)
		case errors.Is(r.err, context.Canceled):
			return zero, context.Canceled
		case errors.Is(r.err, context.DeadlineExceeded):
			return zero, context.DeadlineExceeded
		case r.err != nil:
			return zero, errPrompt
		default:
			return r.value, nil
		}
	}
}

func agentSigners(ctx context.Context) ([]ssh.Signer, func(), error) {
	socket := os.Getenv("SSH_AUTH_SOCK")
	if socket == "" {
		return nil, nil, errAgent
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, errAgent
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	closeAgent := func() { stop(); conn.Close() }
	signers, err := agent.NewClient(conn).Signers()
	if err != nil {
		closeAgent()
		return nil, nil, errAgent
	}
	return signers, closeAgent, nil
}

// AgentIdentities lists public fingerprints only. The socket is never
// forwarded to an SSH peer or retained by the transport.
func AgentIdentities(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, Endpoint{}.timeout())
	defer cancel()
	signers, closeAgent, err := agentSigners(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	defer closeAgent()
	var ids []string
	for _, s := range signers {
		ids = append(ids, ssh.FingerprintSHA256(s.PublicKey()))
	}
	return ids, ctx.Err()
}

// authentication lives for one handshake only.
type authentication struct {
	ctx        context.Context
	endpoint   Endpoint
	jump       bool
	prompts    Prompts
	algorithms []string
	closeAgent func()
	attempted  bool
	signature  string
}

func (a *authentication) secret() (string, error) {
	if a.prompts.Secret == nil {
		return "", errPrompt
	}
	return prompt(a.ctx, func() (string, error) { return a.prompts.Secret(a.ctx, a.endpoint, a.jump) })
}

func (a *authentication) privateKey() (ssh.Signer, error) {
	info, err := os.Stat(a.endpoint.KeyPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errKey
	}
	data, err := os.ReadFile(a.endpoint.KeyPath)
	if err != nil {
		return nil, errKey
	}
	defer clear(data)
	signer, err := ssh.ParsePrivateKey(data)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		pass, promptErr := a.secret()
		if promptErr != nil {
			return nil, promptErr
		}
		buf := []byte(pass)
		defer clear(buf)
		signer, err = ssh.ParsePrivateKeyWithPassphrase(data, buf)
	}
	if err != nil {
		return nil, errPassphrase
	}
	return signer, nil
}

// Record the signature that was actually produced, and reject an agent
// that ignores RSA SHA-2 flags and substitutes another signature format.
type recordingSigner struct {
	ssh.MultiAlgorithmSigner
	auth *authentication
}

func (s recordingSigner) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	sig, err := s.MultiAlgorithmSigner.SignWithAlgorithm(rand, data, algorithm)
	if err != nil || sig == nil || sig.Format != algorithm {
		if s.auth.endpoint.method() == "agent" {
			return nil, errAgent
		}
		return nil, errSignature
	}
	s.auth.signature = sig.Format + " " + ssh.FingerprintSHA256(s.PublicKey())
	return sig, nil
}

func (a *authentication) signers() ([]ssh.Signer, error) {
	var keys []ssh.Signer
	if a.endpoint.method() == "key" {
		key, err := a.privateKey()
		if err != nil {
			return nil, err
		}
		keys = []ssh.Signer{key}
	} else {
		var err error
		keys, a.closeAgent, err = agentSigners(a.ctx)
		if err != nil {
			return nil, err
		}
		if fp := a.endpoint.AgentFingerprint; fp != "" {
			keys = slices.DeleteFunc(keys, func(k ssh.Signer) bool { return ssh.FingerprintSHA256(k.PublicKey()) != fp })
		}
		if len(keys) == 0 {
			return nil, errIdentity
		}
	}
	var restricted []recordingSigner
	for _, key := range keys {
		signer, ok := key.(ssh.AlgorithmSigner)
		if !ok {
			continue
		}
		var allowed []string
		for _, name := range a.algorithms {
			if _, err := ssh.NewSignerWithAlgorithms(signer, []string{name}); err == nil {
				allowed = append(allowed, name)
			}
		}
		if len(allowed) == 0 {
			continue
		}
		s, err := ssh.NewSignerWithAlgorithms(signer, allowed)
		if err != nil {
			return nil, errSignature
		}
		restricted = append(restricted, recordingSigner{s, a})
	}
	if len(restricted) == 0 {
		return nil, errSignature
	}
	// Preserve the configured preference across different agent key types.
	slices.SortStableFunc(restricted, func(x, y recordingSigner) int {
		first := func(k recordingSigner) int { return slices.Index(a.algorithms, k.Algorithms()[0]) }
		return first(x) - first(y)
	})
	result := make([]ssh.Signer, len(restricted))
	for i, s := range restricted {
		result[i] = s
	}
	return result, nil
}

func (a *authentication) challenge(name, instruction string, questions []string, echo []bool) ([]string, error) {
	if a.prompts.Challenge == nil {
		return nil, errPrompt
	}
	answers, err := prompt(a.ctx, func() ([]string, error) {
		return a.prompts.Challenge(a.ctx, a.endpoint, a.jump, name, instruction, questions, echo)
	})
	if err == nil && len(answers) != len(questions) {
		return nil, errPrompt
	}
	return answers, err
}

// Supply exactly one method after host verification. Never retry a
// partial success with the same credential or switch methods.
func (a *authentication) choose(info *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
	if a.attempted {
		return nil, nil
	}
	if err := a.ctx.Err(); err != nil {
		return nil, err
	}
	var method ssh.AuthMethod
	name := a.endpoint.method()
	switch name {
	case "password":
		method = ssh.PasswordCallback(a.secret)
	case "interactive":
		name = "keyboard-interactive"
		method = ssh.KeyboardInteractive(a.challenge)
	case "key", "agent":
		name = "publickey"
		method = ssh.PublicKeysCallback(a.signers)
	}
	if !slices.Contains(info.AllowedMethods, name) {
		return nil, errAuth
	}
	a.attempted = true
	return method, nil
}
