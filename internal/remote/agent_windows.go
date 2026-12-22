package remote

import (
	"context"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const openSSHAgent = `\\.\pipe\openssh-ssh-agent`

func agentPipe(name string) (string, error) {
	if name == "" {
		name = openSSHAgent
	}
	// Never send agent requests to a network share or a regular file.
	const prefix = `\\.\pipe\`
	if len(name) <= len(prefix) || !strings.EqualFold(name[:len(prefix)], prefix) {
		return "", errAgent
	}
	pipe := name[len(prefix):]
	if pipe == "." || pipe == ".." || strings.ContainsAny(pipe, `\/: `) {
		return "", errAgent
	}
	return name, nil
}

func dialAgent(ctx context.Context) (io.ReadWriteCloser, error) {
	name, err := agentPipe(os.Getenv("SSH_AUTH_SOCK"))
	if err != nil {
		return nil, err
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, errAgent
	}
	// Go registers overlapped pipe handles with the poller so Close on
	// handshake cancellation also interrupts a blocked agent read.
	flags := uint32(windows.FILE_FLAG_OVERLAPPED)
	// Only the standard OpenSSH service needs to impersonate the client.
	if !strings.EqualFold(name, openSSHAgent) {
		flags |= windows.SECURITY_SQOS_PRESENT | windows.SECURITY_IDENTIFICATION
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, flags, 0)
		if err == nil {
			return os.NewFile(uintptr(h), name), nil
		}
		if err != windows.ERROR_PIPE_BUSY {
			return nil, errAgent
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
