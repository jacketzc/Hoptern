package remote

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"golang.org/x/crypto/ssh"
)

// pkg/sftp v1 exposes the extension list but not copy-data or raw handles.
// Use a dedicated subsystem on the browser's authenticated SSH connection.
// Handles never cross channels. Only one bounded request is outstanding.
type copyChannel struct {
	io.ReadWriter
	id uint32
}

func (c *copyChannel) exchange(packet []byte) ([]byte, error) {
	data := binary.BigEndian.AppendUint32(nil, uint32(len(packet)))
	data = append(data, packet...)
	if n, err := c.Write(data); err != nil {
		return nil, err
	} else if n != len(data) {
		return nil, io.ErrShortWrite
	}
	var size [4]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n < 5 || n > 65536 {
		return nil, errors.New("invalid SFTP response size")
	}
	response := make([]byte, n)
	_, err := io.ReadFull(c, response)
	return response, err
}

func (c *copyChannel) request(op byte, args any) (string, error) {
	c.id++
	packet := binary.BigEndian.AppendUint32([]byte{op}, c.id)
	b, err := c.exchange(append(packet, ssh.Marshal(args)...))
	if err != nil {
		return "", err
	}
	if binary.BigEndian.Uint32(b[1:]) != c.id {
		return "", errors.New("unexpected SFTP request ID")
	}
	if b[0] == 101 && len(b) >= 9 { // SSH_FXP_STATUS
		code := binary.BigEndian.Uint32(b[5:])
		if code != 0 {
			return "", fmt.Errorf("SFTP copy failed (status %d)", code)
		}
		if op != 3 {
			return "", nil
		}
	}
	if op == 3 && b[0] == 102 { // OPEN → HANDLE
		var h struct{ Handle string }
		if ssh.Unmarshal(b[5:], &h) == nil && len(h.Handle) <= 256 {
			return h.Handle, nil
		}
	}
	return "", errors.New("unexpected SFTP copy reply")
}

func serverCopy(rw io.ReadWriter, source, partial string, length int64) error {
	c := copyChannel{ReadWriter: rw}
	b, err := c.exchange([]byte{1, 0, 0, 0, 3})
	if err != nil {
		return err
	}
	if b[0] != 2 || binary.BigEndian.Uint32(b[1:]) != 3 {
		return errors.New("SFTP v3 required")
	}
	// Open input read-only, staging output write-only, create exclusive, 0600.
	in, err := c.request(3, struct {
		Path         string
		Flags, Attrs uint32
	}{source, 1, 0})
	if err != nil {
		return err
	}
	out, err := c.request(3, struct {
		Path               string
		Flags, Attrs, Mode uint32
	}{partial, 2 | 8 | 32, 4, 0600})
	if err != nil {
		return err
	}
	if length > 0 {
		_, err = c.request(200, struct {
			Name, Source   string
			Offset, Length uint64
			Destination    string
			Start          uint64
		}{"copy-data", in, 0, uint64(length), out, 0})
		if err != nil {
			return err
		}
	}
	for _, handle := range []string{out, in} {
		if _, err = c.request(4, struct{ Handle string }{handle}); err != nil {
			return err
		}
	}
	return nil
}

func copyOnLink(ctx context.Context, l *link, source, partial string, length int64, slot chan struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer func() { <-slot }()
		ch, requests, err := l.OpenChannel("session", nil)
		if err != nil {
			done <- errors.New("SSH copy channel unavailable")
			return
		}
		defer ch.Close()
		stop := context.AfterFunc(ctx, func() { ch.Close() })
		defer stop()
		go ssh.DiscardRequests(requests)
		ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
		if err != nil || !ok {
			done <- errors.New("SFTP subsystem unavailable")
			return
		}
		done <- serverCopy(ch, source, partial, length)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
