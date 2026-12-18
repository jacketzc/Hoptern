package remote

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

var (
	errChanged   = errors.New("SSH host key changed. Verify the new fingerprint independently before updating known_hosts")
	errUntrusted = errors.New("SSH host key not accepted")
	errTrustFile = errors.New("cannot verify or save SSH known_hosts")
	trustMu      sync.Mutex // serialize file transactions across managers in this process
)

func hostVerifier(ctx context.Context, dir string, pinned *string, confirm func(context.Context, string, string) bool) ssh.HostKeyCallback {
	return func(addr string, remote net.Addr, key ssh.PublicKey) error {
		if _, cert := key.(*ssh.Certificate); cert {
			return errUntrusted
		}
		fp := ssh.FingerprintSHA256(key)
		// Rekey is independent of the opening tab's lifetime.
		if *pinned != "" {
			if fp != *pinned {
				return errChanged
			}
			return nil
		}
		path := filepath.Join(dir, "known_hosts")
		err := checkHost(ctx, path, addr, remote, key, false)
		if err == errUntrusted && confirm != nil && ctx.Err() == nil && confirm(ctx, addr, fp) {
			err = checkHost(ctx, path, addr, remote, key, true)
		}
		if err == nil {
			*pinned = fp
			confirm = nil
		}
		return err
	}
}

// Check again under the same lock used to save. Never hold it over a UI prompt.
func checkHost(ctx context.Context, path, addr string, remote net.Addr, key ssh.PublicKey, accepted bool) error {
	trustMu.Lock()
	defer trustMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return errTrustFile
		}
		check, err := knownhosts.New(path)
		if err != nil {
			return errTrustFile
		}
		err = check(addr, remote, key)
		if err == nil {
			return nil
		}
		var unknown *knownhosts.KeyError
		if !errors.As(err, &unknown) || len(unknown.Want) != 0 {
			return errChanged
		}
	} else if !os.IsNotExist(err) {
		return errTrustFile
	}
	if !accepted {
		return errUntrusted
	}
	if err := saveHost(path, knownhosts.Line([]string{addr}, key)); err != nil {
		return errTrustFile
	}
	return nil
}

func saveHost(path, line string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	f, err := os.CreateTemp(dir, ".known_hosts-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(append(data, line...), '\n'))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
