package netprobe

import (
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func (k keys) agentSigner(t *testing.T) ssh.Signer {
	ring := agent.NewKeyring()
	check(t, ring.Add(agent.AddedKey{PrivateKey: k.private}))
	a, b := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- agent.ServeAgent(ring, b) }()
	t.Cleanup(func() {
		a.Close()
		err := receive(t, done)
		b.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			t.Error(err)
		}
	})
	ss, err := agent.NewClient(a).Signers()
	check(t, err)
	if len(ss) != 1 {
		t.Fatal("expected exactly one ephemeral Agent key")
	}
	return ss[0]
}

// Count actual signatures, not unsigned public key offers.
type trace struct {
	ssh.AlgorithmSigner
	formats []string
}

func (s *trace) SignWithAlgorithm(r io.Reader, msg []byte, alg string) (*ssh.Signature, error) {
	sig, err := s.AlgorithmSigner.SignWithAlgorithm(r, msg, alg)
	if err == nil {
		s.formats = append(s.formats, sig.Format)
	}
	return sig, err
}

func TestV14(t *testing.T) {
	k := newKeys(t)
	for _, kind := range []string{"private", "agent"} {
		for _, mode := range []string{"prefer512", "prefer256", "only256", "reject"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				c, s := k.configs()
				signer := k.user
				if kind == "agent" {
					signer = k.agentSigner(t)
				}
				tr := &trace{AlgorithmSigner: signer.(ssh.AlgorithmSigner)}
				allow := []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
				s.PublicKeyAuthAlgorithms = []string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512}
				var verified string
				s.VerifiedPublicKeyCallback = func(_ ssh.ConnMetadata, _ ssh.PublicKey, p *ssh.Permissions, format string) (*ssh.Permissions, error) {
					verified = format
					return p, nil
				}
				switch mode {
				case "prefer256":
					allow, s.PublicKeyAuthAlgorithms = s.PublicKeyAuthAlgorithms, allow
				case "only256", "reject":
					allow = allow[1:]
				}
				if mode == "reject" {
					s.PublicKeyAuthAlgorithms = []string{ssh.KeyAlgoRSASHA512}
				}
				restricted, err := ssh.NewSignerWithAlgorithms(tr, allow)
				check(t, err)
				c.Auth = []ssh.AuthMethod{ssh.PublicKeys(restricted)}
				_, err = connect(t, c, s)
				if mode == "reject" {
					if err == nil || !strings.Contains(err.Error(), "no common public key signature algorithm") || len(tr.formats) != 0 || verified != "" {
						t.Fatalf("expected authentication rejection without signature, got %v %v", err, tr.formats)
					}
					t.Log("signature mismatch, signatures=0")
					return
				}
				check(t, err)
				if !slices.Equal(tr.formats, allow[:1]) || verified != allow[0] {
					t.Fatalf("signature formats %v, server verified %q", tr.formats, verified)
				}
				t.Logf("signed and verified=%s", verified)
			})
		}
	}
	for _, mode := range []string{"priority", "reverse", "KEX", "cipher", "MAC", "host", "changed-key"} {
		t.Run(mode, func(t *testing.T) {
			c, s := k.configs()
			s.AddHostKey(k.alt)
			c.KeyExchanges = []string{"curve25519-sha256", "ecdh-sha2-nistp256"}
			c.Ciphers = []string{"aes128-ctr", "aes256-ctr"}
			c.MACs = []string{"hmac-sha2-256", "hmac-sha2-512"}
			c.HostKeyAlgorithms = []string{ssh.KeyAlgoED25519, ssh.KeyAlgoRSASHA256}
			reverse := func(v []string) []string { return []string{v[1], v[0]} }
			s.KeyExchanges = reverse(c.KeyExchanges)
			s.Ciphers = reverse(c.Ciphers)
			s.MACs = reverse(c.MACs)
			switch mode {
			case "reverse":
				c.KeyExchanges, c.Ciphers, c.MACs = s.KeyExchanges, s.Ciphers, s.MACs
				s.KeyExchanges, s.Ciphers, s.MACs = reverse(c.KeyExchanges), reverse(c.Ciphers), reverse(c.MACs)
				c.HostKeyAlgorithms = reverse(c.HostKeyAlgorithms)
				c.HostKeyCallback = ssh.FixedHostKey(k.alt.PublicKey())
			case "KEX":
				c.KeyExchanges = c.KeyExchanges[:1]
				s.KeyExchanges = s.KeyExchanges[:1]
			case "cipher":
				c.Ciphers = c.Ciphers[:1]
				s.Ciphers = s.Ciphers[:1]
			case "MAC":
				c.MACs = c.MACs[:1]
				s.MACs = s.MACs[:1]
			case "host":
				c.HostKeyAlgorithms = []string{ssh.KeyAlgoECDSA256}
			case "changed-key":
				c.HostKeyCallback = ssh.FixedHostKey(k.alt.PublicKey())
			}
			x, err := connect(t, c, s)
			if mode == "changed-key" {
				if err == nil || !strings.Contains(err.Error(), "host key mismatch") {
					t.Fatalf("expected pin refusal: %v", err)
				}
				return
			}
			if mode != "priority" && mode != "reverse" {
				var mismatch *ssh.AlgorithmNegotiationError
				group := map[string]string{"KEX": "key exchange", "cipher": "cipher", "MAC": "MAC", "host": "host key"}
				if !errors.As(err, &mismatch) || !strings.HasSuffix(mismatch.What, group[mode]) {
					t.Fatalf("expected negotiation error: %v", err)
				}
				t.Log(err)
				return
			}
			check(t, err)
			a := x.client.Conn.(ssh.AlgorithmsConnMetadata).Algorithms()
			t.Logf("negotiated %+v", a)
			if a.KeyExchange != c.KeyExchanges[0] || a.HostKey != c.HostKeyAlgorithms[0] ||
				a.Read.Cipher != c.Ciphers[0] || a.Write.Cipher != c.Ciphers[0] ||
				a.Read.MAC != c.MACs[0] || a.Write.MAC != c.MACs[0] {
				t.Fatal("unexpected selection")
			}
		})
	}
}
