package remote

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestMappingPendingDisconnect(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := profile.Mapping{ID: "pending", ProfileID: p.target.ID, Kind: profile.SOCKS, ListenIP: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Name: "Pending"}
	l.Close()
	entered := make(chan struct{})
	prompt := Prompts{Trust: func(ctx context.Context, _, _ string) bool { close(entered); <-ctx.Done(); return true }}
	f, done, err := m.StartMapping(t.Context(), p.target, r, prompt, func() { t.Error("late listen") })
	if err != nil {
		t.Fatal(err)
	}
	receive(t, entered)
	m.Disconnect(p.target.ID)
	if receive(t, done) == nil || f.Listening.Load() || m.Connected(p.target) {
		t.Fatal("pending start survived disconnect")
	}
	l, err = net.Listen("tcp4", r.Listen())
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

func TestMappingConsentAndCommands(t *testing.T) {
	r := profile.Mapping{ID: "rule", ProfileID: "p", Name: "test", Kind: profile.SOCKS, ListenIP: "0.0.0.0", Port: 12345}
	if r.Valid() {
		t.Fatal("unconfirmed public listener")
	}
	r.ApprovedIP = r.ListenIP
	if !r.Valid() {
		t.Fatal("confirmed listener")
	}
	r.ListenIP = "::"
	if r.Valid() {
		t.Fatal("consent reused after address change")
	}
	for _, command := range []byte{2, 3} {
		client, server := net.Pipe()
		done := make(chan error, 1)
		go func() { defer server.Close(); _, e := socksTarget(server); done <- e }()
		client.SetDeadline(time.Now().Add(time.Second))
		client.Write([]byte{5, 1, 0})
		var reply [10]byte
		if _, err := io.ReadFull(client, reply[:2]); err != nil || reply[1] != 0 {
			t.Fatal("method", err)
		}
		client.Write([]byte{5, command, 0, 1})
		if _, err := io.ReadFull(client, reply[:]); err != nil || reply[1] != 7 || receive(t, done) == nil {
			t.Fatal("unsupported command", err)
		}
		client.Close()
	}
}
