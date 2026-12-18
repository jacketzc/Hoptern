package remote

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestValidateAndLegacyOptions(t *testing.T) {
	target := Target{ID: "one", Host: "::1", User: "tester", Port: 22}
	if err := Validate(target); err != nil || target.endpoint().timeout() != 15*time.Second {
		t.Fatal("defaults", err)
	}
	for _, edit := range []func(*Target){
		func(x *Target) { x.Jump = x.endpoint() },
		func(x *Target) { x.Jump.ID = "invalid" },
		func(x *Target) { x.Timeout = -1 },
		func(x *Target) { x.Keepalive = -1 },
		func(x *Target) { x.Auth = "key" },
		func(x *Target) { x.Auth = "unknown" },
		func(x *Target) { x.Host = "*.invalid" },
	} {
		x := target
		edit(&x)
		if Validate(x) == nil {
			t.Fatal("invalid settings accepted")
		}
	}
	secure, all := Options(false), Options(true)
	for i, list := range all {
		if len(list) <= len(secure[i]) || !slices.Equal(list[:len(secure[i])], secure[i]) {
			t.Fatal("legacy options", i)
		}
		x := target
		for _, bad := range []string{" ", ",", list[0] + ",", list[0] + "," + list[0], "invalid", list[len(list)-1]} {
			x.Algorithms[i] = bad
			if Validate(x) == nil {
				t.Fatal("bad override", i)
			}
		}
		x.Legacy = true
		if err := Validate(x); err != nil {
			t.Fatal("explicit legacy", i, err)
		}
		x.Algorithms[i] = ""
		effective, err := x.endpoint().policy()
		if err != nil || !slices.Equal(effective[i], secure[i]) {
			t.Fatal("implicit downgrade", i)
		}
	}
	for _, name := range all[3] {
		if strings.Contains(name, "cert") {
			t.Fatal("host certificate exposed")
		}
	}
	secure[0][0] = ""
	if Options(false)[0][0] == "" {
		t.Fatal("shared option storage")
	}
}

func rsaIdentity(t *testing.T) (*rsa.PrivateKey, ssh.Signer) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, signer
}

func TestNegotiatedPreferenceAndReuse(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	_, host := rsaIdentity(t)
	cfg := &ssh.ServerConfig{PasswordCallback: p.host.Load().PasswordCallback}
	cfg.AddHostKey(host)
	p.host.Store(cfg)
	target := p.target
	target.CredentialRef = rand.Text()
	target.Algorithms = [5]string{
		ssh.KeyExchangeECDHP384 + "," + ssh.KeyExchangeCurve25519,
		ssh.CipherAES256CTR + "," + ssh.CipherAES128GCM,
		ssh.HMACSHA512 + "," + ssh.HMACSHA256ETM,
		ssh.KeyAlgoRSASHA512 + "," + ssh.KeyAlgoRSASHA256,
	}
	first := open(t, t.Context(), m, target, p.password)
	a := p.negotiated.Load()
	if a.KeyExchange != ssh.KeyExchangeECDHP384 || a.HostKey != ssh.KeyAlgoRSASHA512 ||
		a.Read.Cipher != ssh.CipherAES256CTR || a.Read.MAC != ssh.HMACSHA512 || a.Read != a.Write {
		t.Fatal("server observed wrong preferences")
	}
	for _, want := range []string{a.KeyExchange, a.HostKey, a.Read.Cipher, a.Read.MAC, "Client → server", "Server → client", ssh.FingerprintSHA256(host.PublicKey())} {
		if !strings.Contains(first.Details(), want) {
			t.Fatal("missing actual result", want)
		}
	}
	if strings.Contains(first.Details(), p.password) || strings.Contains(first.Details(), target.CredentialRef) {
		t.Fatal("sensitive details")
	}
	for i := range 4 {
		parts := strings.Split(target.Algorithms[i], ",")
		target.Algorithms[i] = parts[1] + "," + parts[0]
	}
	second := open(t, t.Context(), m, target, p.password)
	a = p.negotiated.Load()
	if a.KeyExchange != ssh.KeyExchangeCurve25519 || a.HostKey != ssh.KeyAlgoRSASHA256 || a.Write.Cipher != ssh.CipherAES128GCM ||
		strings.Count(second.Details(), "AEAD") != 2 || strings.Contains(second.Details(), ssh.HMACSHA256ETM) {
		t.Fatal("AEAD or policy reuse")
	}
	target.CredentialRef = rand.Text()
	open(t, t.Context(), m, target, p.password)
	target.Auth = "password"
	open(t, t.Context(), m, target, p.password)
	if p.connections.Load() != 4 {
		t.Fatal("wrong policy or credential reused")
	}
	echo(t, first, "old")
	echo(t, second, "new")
}

func TestNoCommonAlgorithms(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	cfg := *p.host.Load()
	cfg.KeyExchanges = []string{ssh.KeyExchangeCurve25519}
	cfg.Ciphers = []string{ssh.CipherAES128CTR}
	cfg.MACs = []string{ssh.HMACSHA256}
	p.host.Store(&cfg)
	for i, name := range []string{ssh.KeyExchangeECDHP256, ssh.CipherAES256CTR, ssh.HMACSHA512, ssh.KeyAlgoRSASHA256} {
		t.Run(name, func(t *testing.T) {
			target := p.target
			target.Algorithms[1] = ssh.CipherAES128CTR
			target.Algorithms[i] = name
			if err := m.Test(t.Context(), target, withPassword(p.password)); !errors.Is(err, errNegotiation) {
				t.Fatal(err)
			}
		})
	}
	if p.passwords.Load() != 0 {
		t.Fatal("authentication after negotiation failure")
	}
	cfg2 := cfg
	cfg2.MACs = []string{ssh.InsecureHMACSHA196}
	p.host.Store(&cfg2)
	target := p.target
	target.Legacy = true
	if err := m.Test(t.Context(), target, withPassword(p.password)); !errors.Is(err, errNegotiation) {
		t.Fatal("implicit legacy", err)
	}
	target.Algorithms[2] = ssh.InsecureHMACSHA196
	if err := m.Test(t.Context(), target, withPassword(p.password)); err != nil {
		t.Fatal(err)
	}
}

func TestSignaturePolicy(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	key, signer := rsaIdentity(t)
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	verified := make(chan string, 8)
	cfg := *p.host.Load()
	cfg.PublicKeyCallback = func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if !slices.Equal(k.Marshal(), signer.PublicKey().Marshal()) {
			return nil, errors.New("wrong identity")
		}
		return nil, nil
	}
	cfg.VerifiedPublicKeyCallback = func(_ ssh.ConnMetadata, _ ssh.PublicKey, _ *ssh.Permissions, alg string) (*ssh.Permissions, error) {
		verified <- alg
		return nil, nil
	}
	for _, method := range []string{"key", "agent"} {
		t.Run(method, func(t *testing.T) {
			p.host.Store(&cfg)
			target := p.target
			target.Auth = method
			if method == "key" {
				target.KeyPath = path
			} else {
				target.AgentFingerprint = tempAgent(t, key)[0]
			}
			for _, alg := range []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256} {
				other := ssh.KeyAlgoRSASHA512
				if alg == other {
					other = ssh.KeyAlgoRSASHA256
				}
				target.Algorithms[4] = alg + "," + other
				s := openWith(t, m, target, Prompts{Trust: accept})
				if receive(t, verified) != alg || !strings.Contains(s.Details(), "Public key signature: "+alg) {
					t.Fatal("wrong signature")
				}
			}
			target.Algorithms[4] = ssh.KeyAlgoED25519
			if err := m.Test(t.Context(), target, withPassword(p.password)); !errors.Is(err, errSignature) {
				t.Fatal("incompatible signer", err)
			}
			restricted := cfg
			restricted.PublicKeyAuthAlgorithms = []string{ssh.KeyAlgoRSASHA512}
			p.host.Store(&restricted)
			target.Algorithms[4] = ssh.KeyAlgoRSASHA256
			if err := m.Test(t.Context(), target, withPassword(p.password)); !errors.Is(err, errSignature) || len(verified) > 0 || p.passwords.Load() != 0 {
				t.Fatal("signature fallback")
			}
		})
	}
}
