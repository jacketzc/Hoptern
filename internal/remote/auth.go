package remote

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// Prompts are called only for a fresh connection. The bool identifies the
// jump host. The caller coordinates dialogs and should honor cancellation.
type Prompts struct {
	Secret func(context.Context, Endpoint, bool) (string, error)
	// RetrySecret may request one fresh handshake after a stored secret
	// is rejected. It must switch Secret to manual input for this hop.
	RetrySecret func(Endpoint, bool) bool
	Challenge   func(context.Context, Endpoint, bool, string, string, []string, []bool) ([]string, error)
	Trust       func(context.Context, string, string) bool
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
	conn, err := dialAgent(ctx)
	if err != nil {
		return nil, nil, errAgent
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	closeAgent := func() { stop(); conn.Close() }
	// Use the agent client's serialized request/reply mode. Concurrent
	// reads and writes on a Windows pipe race on os.File's shared offset.
	// This scope still owns Close, including cancellation of a blocked read.
	signers, err := agent.NewClient(struct{ io.ReadWriter }{conn}).Signers()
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
	keys       keyLoader
	ctx        context.Context
	endpoint   Endpoint
	jump       bool
	prompts    Prompts
	algorithms []string
	closeAgent func()
	remaining  []ssh.Signer
	attempted  bool
	signature  string
}

func (a *authentication) secret() (string, error) {
	if a.prompts.Secret == nil {
		return "", errPrompt
	}
	return prompt(a.ctx, func() (string, error) { return a.prompts.Secret(a.ctx, a.endpoint, a.jump) })
}

type keyLoader struct {
	slots   chan struct{}
	decrypt func([]byte, []byte) (ssh.Signer, error)
}

// Filesystem operations and bcrypt cannot be interrupted by closing the
// SSH socket. Keep their concurrency bounded even when callers leave.
// The worker owns all key buffers and never publishes a late result.
func (a *authentication) privateKey() (ssh.Signer, error) {
	ctx, slots := a.ctx, a.keys.slots
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	type result struct {
		signer ssh.Signer
		err    error
	}
	done := make(chan result)
	go func() {
		defer func() { <-slots }()
		signer, err := a.readKey()
		select {
		case done <- result{signer, err}:
		case <-ctx.Done():
		}
	}()
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case r := <-done:
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return r.signer, r.err
	}
}

func (a *authentication) readKey() (ssh.Signer, error) {
	if a.ctx.Err() != nil {
		return nil, context.Cause(a.ctx)
	}
	info, err := os.Stat(a.endpoint.KeyPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errKey
	}
	if a.ctx.Err() != nil {
		return nil, context.Cause(a.ctx)
	}
	data, err := os.ReadFile(a.endpoint.KeyPath)
	if err != nil {
		return nil, errKey
	}
	defer clear(data)
	if a.ctx.Err() != nil {
		return nil, context.Cause(a.ctx)
	}
	signer, err := ssh.ParsePrivateKey(data)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		pass, promptErr := a.secret()
		if promptErr != nil {
			return nil, promptErr
		}
		buf := []byte(pass)
		defer clear(buf)
		signer, err = a.keys.decrypt(data, buf)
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
		s.auth.remaining = nil // Never retry a signing failure.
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
	// x/crypto negotiates within each signer before moving to the next
	// one. Offer candidates in algorithm order so a lower-ranked RSA
	// alternative cannot jump ahead of a different agent identity.
	var candidates []ssh.Signer
	// Keep consecutive preferences for the same identity together. In
	// particular, a file key or fingerprint selection gets just one offer.
	last := -1
	var allowed []string
	for _, name := range a.algorithms {
		for i, key := range keys {
			signer, ok := key.(ssh.AlgorithmSigner)
			if !ok {
				continue
			}
			if _, err := ssh.NewSignerWithAlgorithms(signer, []string{name}); err != nil {
				continue
			}
			if i != last {
				last = i
				allowed = nil
				candidates = append(candidates, nil)
			}
			allowed = append(allowed, name)
			s, err := ssh.NewSignerWithAlgorithms(signer, allowed)
			if err != nil {
				return nil, errSignature
			}
			candidates[len(candidates)-1] = recordingSigner{s, a}
		}
	}
	if len(candidates) == 0 {
		return nil, errSignature
	}
	return candidates, nil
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

// Stay with the selected authentication method. Offer one public key
// candidate per call so each gets independent server-sig-algs negotiation.
// Stop after signing, partial success, a local signing error or method withdrawal.
func (a *authentication) choose(info *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
	if a.attempted && (len(a.remaining) == 0 || len(info.PartialSuccessMethods) != 0 || a.signature != "") {
		return nil, nil
	}
	if err := a.ctx.Err(); err != nil {
		return nil, err
	}
	name := a.endpoint.method()
	switch name {
	case "interactive":
		name = "keyboard-interactive"
	case "key", "agent":
		name = "publickey"
	}
	if !slices.Contains(info.AllowedMethods, name) {
		return nil, errAuth
	}
	if name == "publickey" && !a.attempted {
		keys, err := a.signers()
		if err != nil {
			return nil, err
		}
		a.remaining = keys
	}
	a.attempted = true
	switch name {
	case "password":
		return ssh.PasswordCallback(a.secret), nil
	case "keyboard-interactive":
		return ssh.KeyboardInteractive(a.challenge), nil
	case "publickey":
		signer := a.remaining[0]
		a.remaining = a.remaining[1:]
		return ssh.PublicKeys(signer), nil
	default:
		return nil, errAuth
	}
}
