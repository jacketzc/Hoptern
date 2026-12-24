// Package sftptest connects loopback test clients to temporary files.
package sftptest

import (
	"io"

	"github.com/pkg/sftp"
)

func OpenSSHServer() string { return "/usr/lib/openssh/sftp-server" }

func Path(name string) string { return name }
func New(conn io.ReadWriteCloser, dir string) (*sftp.Server, error) {
	return sftp.NewServer(conn, sftp.WithServerWorkingDirectory(dir))
}
