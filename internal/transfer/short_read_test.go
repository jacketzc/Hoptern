package transfer

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync/atomic"
	"testing"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/pkg/sftp"
)

// Limit READ requests at the loopback server boundary so its normal
// DATA responses deliver fewer bytes than the client requested.
type shortReadServer struct {
	net.Conn
	pending   []byte
	shortened atomic.Int32
}

func (s *shortReadServer) Read(b []byte) (int, error) {
	if len(s.pending) == 0 {
		var header [4]byte
		if _, err := io.ReadFull(s.Conn, header[:]); err != nil {
			return 0, err
		}
		n := binary.BigEndian.Uint32(header[:])
		if n > 1<<20 || n < 1 {
			return 0, io.ErrUnexpectedEOF
		}
		packet := make([]byte, n+4)
		copy(packet, header[:])
		if _, err := io.ReadFull(s.Conn, packet[4:]); err != nil {
			return 0, err
		}
		length := packet[len(packet)-4:]
		if packet[4] == 5 && binary.BigEndian.Uint32(length) > 16384 {
			binary.BigEndian.PutUint32(length, 16384)
			s.shortened.Add(1)
		}
		s.pending = packet
	}
	n := copy(b, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

func TestShortDataVerification(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		a, b := net.Pipe()
		server := &shortReadServer{Conn: a}
		srv, err := sftp.NewServer(server)
		must(t, err)
		done := make(chan struct{})
		go func() { defer close(done); defer srv.Close(); _ = srv.Serve() }()
		client, err := sftp.NewClientPipe(b, b, sftp.UseConcurrentReads(false))
		must(t, err)
		defer client.Close()
		m := queue(t, t.TempDir(), func(context.Context, remote.Target) (Lease, error) {
			return Lease{Client: client, HostKey: "test", Done: done, Release: func() { client.Close(); <-done }}, nil
		})
		data := bytes.Repeat([]byte("short-response"), 25001)
		req := request(t, up, data)
		must(t, m.Enqueue([]Request{req}))
		await(t, m, 0, state(Completed))
		checkFile(t, req.Destination, data)
		if server.shortened.Load() < 10 {
			t.Fatal("short responses not exercised")
		}
	})
}
