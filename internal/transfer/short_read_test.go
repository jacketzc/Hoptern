package transfer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/sftptest"
	"github.com/pkg/sftp"
)

// Limit READ requests at the loopback server boundary so its normal
// DATA responses deliver fewer bytes than the client requested.
type shortReadServer struct {
	net.Conn
	pending   []byte
	shortened atomic.Int32
	reject    byte
	rejected  atomic.Bool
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
		// For error tests, make the loopback server reject the requested
		// file operation. Leave the initial trailer WRITE intact.
		if packet[4] == s.reject && len(packet) > 13 {
			handleLen := int(binary.BigEndian.Uint32(packet[9:]))
			if s.reject != 6 || binary.BigEndian.Uint64(packet[13+handleLen:]) == 0 {
				packet[13] = '!'
				s.rejected.Store(true)
			}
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
		srv, err := sftptest.New(server, "/")
		must(t, err)
		done := make(chan struct{})
		go func() { defer close(done); defer srv.Close(); _ = srv.Serve() }()
		client, err := sftp.NewClientPipe(b, b, sftp.UseConcurrentReads(false))
		must(t, err)
		defer func() { client.Close(); <-done }()
		m := queue(t, t.TempDir(), func(context.Context, remote.Target) (Lease, error) {
			return Lease{Client: client, HostKey: "test", Done: done}, nil
		})
		data := bytes.Repeat([]byte("short-response"), 25001)
		req := request(t, up, data)
		must(t, m.Enqueue([]Request{req}))
		await(t, m, 0, state(Completed))
		checkFile(t, req.Destination, data)
		if up {
			// Ordinary uploads no longer read back the payload. Exercise bounded
			// short responses through the explicit verification path.
			same, err := CompareSHA256(t.Context(), client, req.Source, req.Destination)
			if err != nil || !same {
				t.Fatal("comparison failed", err)
			}
		}
		if server.shortened.Load() < 10 {
			t.Fatal("short responses not exercised")
		}
	})
}

func TestTransferIOFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		upload bool
		op     byte
		want   int64
	}{
		{"payload write", true, 6, 0},
		{"writer close", true, 4, 7},
		{"reader close", false, 4, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := net.Pipe()
			server := &shortReadServer{Conn: a, reject: tc.op}
			srv, err := sftptest.New(server, "/")
			must(t, err)
			done := make(chan struct{})
			go func() { defer close(done); defer srv.Close(); _ = srv.Serve() }()
			client, err := sftp.NewClientPipe(b, b)
			must(t, err)
			defer func() { client.Close(); <-done }()
			m := queue(t, t.TempDir(), func(context.Context, remote.Target) (Lease, error) {
				return Lease{Client: client, HostKey: "test", Done: done}, nil
			})
			req := request(t, tc.upload, []byte("payload"))
			must(t, m.Enqueue([]Request{req}))
			j := await(t, m, 0, state(Failed))
			if !server.rejected.Load() || j.Offset != tc.want || j.InCommit {
				t.Fatal("wrong failure state", j.Offset, j.Reason)
			}
			if _, err := os.Lstat(req.Destination); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("published after I/O error", err)
			}
		})
	}
}
