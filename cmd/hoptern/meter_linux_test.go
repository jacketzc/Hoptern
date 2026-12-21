//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"golang.org/x/crypto/ssh"
)

// Count only SFTP DATA and WRITE string lengths at the loopback subsystem.
// A single fixture transfer uses sequential opens. No SSH framing, metadata
// or protocol headers enter the totals. Split and coalesced frames are legal.
type fileMeter struct {
	sync.Mutex
	final                     string
	upload, openedFinal       bool
	opens, finalOpen          int
	payloadRead, payloadWrite int
	verifyRead, cleanupRead   int
	markerRead, markerWrite   int
}

type meterChannel struct {
	ssh.Channel
	meter               *fileMeter
	requests, responses []byte
}

func (c *meterChannel) Read(b []byte) (int, error) {
	n, err := c.Channel.Read(b)
	c.frames(&c.requests, b[:n], true)
	return n, err
}

func (c *meterChannel) Write(b []byte) (int, error) {
	c.frames(&c.responses, b, false)
	return c.Channel.Write(b)
}

func (c *meterChannel) frames(buf *[]byte, b []byte, request bool) {
	m := c.meter
	m.Lock()
	defer m.Unlock()
	*buf = append(*buf, b...)
	u32 := func(p []byte) int { return int(binary.BigEndian.Uint32(p)) }
	for len(*buf) >= 4 {
		n := u32(*buf) + 4
		if len(*buf) < n {
			return
		}
		p := (*buf)[4:n]
		*buf = (*buf)[n:]
		switch {
		case request && p[0] == 3: // SSH_FXP_OPEN
			m.opens++
			if string(p[9:9+u32(p[5:])]) == m.final {
				m.openedFinal = true
				m.finalOpen = m.opens
			}
		case request && p[0] == 6: // SSH_FXP_WRITE
			pos := 9 + u32(p[5:])
			size := u32(p[pos+8:])
			if binary.BigEndian.Uint64(p[pos:]) == meterSize {
				m.markerWrite += size
			} else {
				m.payloadWrite += size
			}
		case !request && p[0] == 103: // SSH_FXP_DATA
			size := u32(p[5:])
			switch {
			case !m.upload && m.opens == 1:
				m.payloadRead += size
			case m.upload && size == 32:
				m.markerRead += size
			case m.upload && m.openedFinal && m.opens > m.finalOpen:
				m.cleanupRead += size
			default:
				m.verifyRead += size
			}
		}
	}
}

const meterSize = 2 << 20

func TestFileTraffic(t *testing.T) {
	data := bytes.Repeat([]byte("Hoptern!"), meterSize/8)
	for _, direction := range []string{"upload", "download"} {
		t.Run(direction, func(t *testing.T) {
			dir := t.TempDir()
			peer := loopbackFiles(t, dir)
			req := transfer.Request{Target: destination(profile.Data{}, peer.Profile), Upload: direction == "upload", Source: filepath.Join(t.TempDir(), "data"), Destination: filepath.Join(peer.root, "data")}
			if !req.Upload {
				req.Source, req.Destination = req.Destination, req.Source
			}
			if err := os.WriteFile(req.Source, data, 0600); err != nil {
				t.Fatal(err)
			}
			meter := &fileMeter{upload: req.Upload, final: req.Destination}
			peer.meter.Store(meter)
			q := testTransfers(t, dir)
			if err := q.Enqueue([]transfer.Request{req}); err != nil {
				t.Fatal(err)
			}
			for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				j := q.Snapshot()[0]
				if j.State == transfer.Failed {
					t.Fatal(j.Reason)
				}
				if j.State != transfer.Completed {
					continue
				}
				got, err := os.ReadFile(req.Destination)
				if err != nil || !bytes.Equal(got, data) {
					t.Fatal("payload mismatch", err)
				}
				meter.Lock()
				defer meter.Unlock()
				t.Logf("%s size=%d sha256=%x payloadRead=%d payloadWrite=%d verifyRead=%d cleanupRead=%d markerRead=%d markerWrite=%d totalRead=%d totalWrite=%d", direction, len(data), sha256.Sum256(got), meter.payloadRead, meter.payloadWrite, meter.verifyRead, meter.cleanupRead, meter.markerRead, meter.markerWrite, meter.payloadRead+meter.verifyRead+meter.cleanupRead+meter.markerRead, meter.payloadWrite+meter.markerWrite)
				if req.Upload && (meter.payloadWrite != meterSize || meter.verifyRead != 3*meterSize || meter.cleanupRead != 2*meterSize || meter.markerRead != 64 || meter.markerWrite != 32) {
					t.Fatal("unexpected upload verification traffic")
				}
				if !req.Upload && (meter.payloadRead != meterSize || meter.verifyRead != meterSize || meter.cleanupRead != 0 || meter.payloadWrite != 0) {
					t.Fatal("unexpected download verification traffic")
				}
				if peer.sessions.Load() != 1 || meter.payloadRead+meter.payloadWrite != meterSize || meter.verifyRead < meterSize {
					t.Fatal("unexpected traffic")
				}
				return
			}
			t.Fatal("transfer did not finish")
		})
	}
}
