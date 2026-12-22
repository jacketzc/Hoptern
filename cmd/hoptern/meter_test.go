package main

import (
	"encoding/binary"
	"sync"

	"golang.org/x/crypto/ssh"
)

// Count only SFTP DATA and WRITE string lengths at the loopback subsystem.
// A meter belongs to a single subsystem session. No SSH framing, metadata
// or protocol headers enter the totals. Split and coalesced frames are legal.
type fileMeter struct {
	sync.Mutex
	payloadRead, payloadWrite int
	markerRead, markerWrite   int
	firstWrite                int64
	readBeforeWrite           int
}

type meterChannel struct {
	ssh.Channel
	meter               *fileMeter
	requests, responses []byte
	markerRequests      map[uint32]bool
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
		id := binary.BigEndian.Uint32(p[1:])
		switch {
		case request && p[0] == 5: // SSH_FXP_READ
			pos := 9 + u32(p[5:])
			if binary.BigEndian.Uint64(p[pos:]) == meterSize {
				if c.markerRequests == nil {
					c.markerRequests = make(map[uint32]bool)
				}
				c.markerRequests[id] = true
			}
		case request && p[0] == 6: // SSH_FXP_WRITE
			pos := 9 + u32(p[5:])
			offset := binary.BigEndian.Uint64(p[pos:])
			size := u32(p[pos+8:])
			if offset == meterSize {
				m.markerWrite += size
			} else {
				if m.payloadWrite == 0 {
					m.firstWrite = int64(offset)
					m.readBeforeWrite = m.payloadRead
				}
				m.payloadWrite += size
			}
		case !request && p[0] == 103: // SSH_FXP_DATA
			size := u32(p[5:])
			if c.markerRequests[id] {
				m.markerRead += size
			} else {
				m.payloadRead += size
			}
		}
		if !request {
			delete(c.markerRequests, id)
		}
	}
}

const meterSize = 2 << 20
