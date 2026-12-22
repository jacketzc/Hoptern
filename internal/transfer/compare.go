package transfer

import (
	"context"
	"errors"
	"os"

	"github.com/pkg/sftp"
)

func sameSource(before, after os.FileInfo, remote bool) bool {
	return before.Mode().IsRegular() && after.Mode().IsRegular() && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime()) && (remote || os.SameFile(before, after))
}

// CompareSHA256 is an explicit, read-only comparison of both full files.
// The caller owns the authenticated subsystem and its cancellation.
func CompareSHA256(ctx context.Context, client *sftp.Client, local, remote string) (bool, error) {
	if client == nil || !Paths(false).valid(local) || !Paths(true).valid(remote) {
		return false, os.ErrInvalid
	}
	a, b := filesystem{}, filesystem{client}
	left, err := a.checksum(ctx, local)
	if err != nil {
		return false, err
	}
	right, err := b.checksum(ctx, remote)
	if err != nil {
		return false, err
	}
	return left == right, nil
}

func (fs filesystem) checksum(ctx context.Context, name string) (string, error) {
	if err := fs.checkParents(name); err != nil {
		return "", err
	}
	info, err := fs.stat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 {
		return "", errors.New("expected a regular file")
	}
	v, err := fs.version(ctx, name, info)
	if err != nil {
		return "", err
	}
	return v.Digest, nil
}
