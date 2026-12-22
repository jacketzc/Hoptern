package remote

import (
	"context"
	"io"
	"net"
	"os"
)

func dialAgent(ctx context.Context) (io.ReadWriteCloser, error) {
	socket := os.Getenv("SSH_AUTH_SOCK")
	if socket == "" {
		return nil, errAgent
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", socket)
}
