package remote

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

func socksReply(w io.Writer, status byte) error {
	_, err := w.Write([]byte{5, status, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

// Read exactly the handshake, preserving any pipelined application data.
// Domain names are forwarded verbatim for resolution by the SSH server.
func socksTarget(c net.Conn) (string, error) {
	invalid := errors.New("invalid SOCKS5 request")
	var buf [255]byte
	read := func(n int) bool { _, err := io.ReadFull(c, buf[:n]); return err == nil }
	if !read(2) || buf[0] != 5 {
		return "", invalid
	}
	n := int(buf[1])
	if !read(n) || !slices.Contains(buf[:n], 0) {
		c.Write([]byte{5, 255})
		return "", invalid
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return "", err
	}
	if !read(4) || buf[0] != 5 || buf[2] != 0 {
		return "", invalid
	}
	if buf[1] != 1 {
		socksReply(c, 7)
		return "", invalid
	}
	var host string
	switch buf[3] {
	case 1, 4:
		n = 4
		if buf[3] == 4 {
			n = 16
		}
		if !read(n) {
			return "", invalid
		}
		host = net.IP(buf[:n]).String()
	case 3:
		if !read(1) || buf[0] == 0 {
			return "", invalid
		}
		n = int(buf[0])
		if !read(n) {
			return "", invalid
		}
		host = string(buf[:n])
		if strings.ContainsAny(host, ":[]") || strings.ContainsFunc(host, unicode.IsControl) {
			return "", invalid
		}
	default:
		socksReply(c, 8)
		return "", invalid
	}
	if !read(2) {
		return "", invalid
	}
	port := binary.BigEndian.Uint16(buf[:2])
	if port == 0 {
		socksReply(c, 1)
		return "", invalid
	}
	return net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}
