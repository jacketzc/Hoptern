package netprobe

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const loop = "127.0.0.1"
const limit = 15 * time.Second

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func receive[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v, ok := <-c:
		if !ok {
			t.Fatal("unexpected channel close")
		}
		return v
	case <-time.After(limit):
		t.Fatal("fixture timed out")
	}
	panic("unreachable")
}

func listen(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(t, err)
	t.Cleanup(func() { l.Close() })
	return l
}

// Use only sockets created by this test. Check the reverse tuple before
// exchanging any protocol data, including on the forwarding listeners.
func pair(t *testing.T, l *net.TCPListener) (net.Conn, net.Conn) {
	t.Helper()
	end := time.Now().Add(limit)
	check(t, l.SetDeadline(end))
	a, err := net.DialTimeout("tcp4", l.Addr().String(), limit)
	check(t, err)
	t.Cleanup(func() { a.Close() })
	b, err := l.AcceptTCP()
	check(t, err)
	t.Cleanup(func() { b.Close() })
	if a.LocalAddr().String() != b.RemoteAddr().String() || a.RemoteAddr().String() != b.LocalAddr().String() {
		t.Fatal("unexpected peer")
	}
	check(t, a.SetDeadline(end))
	check(t, b.SetDeadline(end))
	return a, b
}

type keys struct {
	host, alt, user ssh.Signer
	private         *rsa.PrivateKey
}

func newKeys(t *testing.T) keys {
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	check(t, err)
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	check(t, err)
	h, err := rsa.GenerateKey(rand.Reader, 2048)
	check(t, err)
	sign := func(key any) ssh.Signer {
		s, err := ssh.NewSignerFromKey(key)
		check(t, err)
		return s
	}
	return keys{sign(ed), sign(h), sign(k), k}
}

var untrusted = errors.New("host identity mismatch")
var denied = errors.New("identity rejected")

func (k keys) configs() (*ssh.ClientConfig, *ssh.ServerConfig) {
	c := &ssh.ClientConfig{
		User: "probe", Auth: []ssh.AuthMethod{ssh.PublicKeys(k.user)},
		HostKeyCallback: func(_ string, _ net.Addr, p ssh.PublicKey) error {
			if !bytes.Equal(p.Marshal(), k.host.PublicKey().Marshal()) {
				return untrusted
			}
			return nil
		},
	}
	s := &ssh.ServerConfig{PublicKeyCallback: func(m ssh.ConnMetadata, p ssh.PublicKey) (*ssh.Permissions, error) {
		if m.User() != c.User || !bytes.Equal(p.Marshal(), k.user.PublicKey().Marshal()) {
			return nil, denied
		}
		return nil, nil
	}}
	s.AddHostKey(k.host)
	return c, s
}

type link struct {
	client   *ssh.Client
	server   *ssh.ServerConn
	channels <-chan ssh.NewChannel
	requests <-chan *ssh.Request
	wire     net.Conn
}

func connect(t *testing.T, c *ssh.ClientConfig, s *ssh.ServerConfig) (*link, error) {
	return handshake(t, listen(t), c, s)
}

func handshake(t *testing.T, l *net.TCPListener, c *ssh.ClientConfig, s *ssh.ServerConfig) (*link, error) {
	t.Helper()
	a, b := pair(t, l)
	x := &link{wire: a}
	done := make(chan error, 1)
	go func() {
		var err error
		x.server, x.channels, x.requests, err = ssh.NewServerConn(b, s)
		done <- err
	}()
	conn, chs, reqs, err := ssh.NewClientConn(a, a.RemoteAddr().String(), c)
	if err != nil {
		a.Close()
	}
	serr := receive(t, done)
	if err != nil {
		return nil, err
	}
	check(t, serr)
	x.client = ssh.NewClient(conn, chs, reqs)
	t.Cleanup(func() {
		x.client.Close()
		x.server.Close()
		x.client.Wait()
		x.server.Wait()
	})
	return x, nil
}

func (k keys) open(t *testing.T) *link {
	c, s := k.configs()
	x, err := connect(t, c, s)
	check(t, err)
	return x
}
