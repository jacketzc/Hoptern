package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path"

	"github.com/pkg/sftp"
)

// The only replacing renames in a move are between disposable names in
// this private directory. Neither argument is ever a user's public path.
type moveProof struct {
	client *sftp.Client
	dir    string
	posix  bool
}

func newMoveProof(c *sftp.Client, parent string) (*moveProof, error) {
	p := &moveProof{client: c, dir: path.Join(parent, ".hoptern-move-"+rand.Text())}
	if err := c.Mkdir(p.dir); err != nil {
		return nil, err
	}
	if err := c.Chmod(p.dir, 0700); err != nil {
		return nil, errors.Join(err, c.RemoveDirectory(p.dir))
	}
	if err := p.checkDir(); err != nil {
		return nil, err
	}
	if version, ok := c.HasExtension("posix-rename@openssh.com"); ok && version == "1" {
		var err error
		p.posix, err = p.control()
		if err != nil {
			return nil, fmt.Errorf("check private move directory %q: %w", p.dir, errors.Join(err, c.RemoveDirectory(p.dir)))
		}
	}
	return p, nil
}

func (p *moveProof) checkDir() error {
	st, err := p.client.Lstat(p.dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm() != 0700 {
		return errStaleEntry
	}
	return nil
}

func (p *moveProof) remove(name string) error {
	if err := p.checkDir(); err != nil {
		return err
	}
	err := p.client.Remove(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// A server that ignores POSIX rename or refuses existing targets cannot
// distinguish hard links. Check the negative case with two distinct empty
// files of the same size. The source must disappear on a real replacement.
func (p *moveProof) control() (ok bool, err error) {
	c := p.client
	a, b := path.Join(p.dir, rand.Text()), path.Join(p.dir, rand.Text())
	var owned []string
	defer func() {
		for _, name := range owned {
			err = errors.Join(err, p.remove(name))
		}
	}()
	for _, name := range []string{a, b} {
		f, e := c.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
		if e != nil {
			return false, nil
		}
		owned = append(owned, name)
		if e = f.Close(); e != nil {
			return false, e
		}
	}
	if c.PosixRename(a, b) != nil {
		return false, nil
	}
	if _, e := c.Lstat(a); !errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	// A second control checks that renaming two links to the same
	// object is a no-op. Some emulated backends remove one link.
	owned = owned[1:]
	a = path.Join(p.dir, rand.Text())
	if c.Link(b, a) != nil {
		return false, nil
	}
	owned = append(owned, a)
	if c.PosixRename(a, b) != nil {
		return false, nil
	}
	for _, name := range []string{a, b} {
		st, e := c.Lstat(name)
		if e != nil || !st.Mode().IsRegular() || st.Size() != 0 {
			return false, nil
		}
	}
	return true, nil
}

// POSIX rename succeeds without removing either name iff they refer to
// the same inode. Only compare private hard links. Even a mismatch cannot
// remove either public file. Repeat after claiming the source to catch
// replacements that preserve every byte and timestamp.
func (p *moveProof) sameLinks(src, dst string) (err error) {
	if err = p.checkDir(); err != nil {
		return err
	}
	c := p.client
	a, b := path.Join(p.dir, rand.Text()), path.Join(p.dir, rand.Text())
	if err = c.Link(src, a); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, p.remove(a)) }()
	if err = c.Link(dst, b); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, p.remove(b)) }()
	if err = c.PosixRename(a, b); err != nil {
		return err
	}
	for _, name := range []string{a, b} {
		st, e := c.Lstat(name)
		if errors.Is(e, os.ErrNotExist) {
			return errStaleEntry
		}
		if e != nil {
			return e
		}
		if !st.Mode().IsRegular() {
			return errStaleEntry
		}
	}
	return nil
}

func (p *moveProof) verify(ctx context.Context, e fileEntry, to string) error {
	if !p.posix {
		return verifyMove(ctx, p.client, e, to)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.sameLinks(e.path, to); err != nil {
		return err
	}
	if err := checkFileEntry(p.client, fileEntry{e.FileInfo, to}); err != nil {
		return err
	}
	return checkFileEntry(p.client, e)
}
