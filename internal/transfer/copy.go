package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"sync"
	"time"

	"github.com/pkg/sftp"
)

type filesystem struct{ client *sftp.Client }

// Only tag refusals from destination operations. Local source access,
// authentication and transport failures must never suggest a new folder.
const UploadDenied = "远端拒绝写入，请改选目录并再次确认 / Remote write denied. Choose another folder and confirm again."

func (fs filesystem) writeError(err error) error {
	if fs.client != nil && errors.Is(err, os.ErrPermission) && !networkError(err) {
		return errors.New(UploadDenied)
	}
	return err
}

type file interface {
	io.ReaderAt
	io.WriterAt
	io.Closer
	Stat() (os.FileInfo, error)
	Chmod(os.FileMode) error
	Truncate(int64) error
}

func (fs filesystem) stat(name string) (os.FileInfo, error) {
	if fs.client != nil {
		return fs.client.Lstat(name)
	}
	return statLocal(name)
}

func (fs filesystem) checkParents(name string) error {
	p := Paths(fs.client != nil)
	// Validate from the root down so even the metadata checks do not
	// traverse an unchecked symbolic link.
	var parents []string
	for dir := p.Dir(name); dir != p.Dir(dir); dir = p.Dir(dir) {
		parents = append(parents, dir)
	}
	for i := len(parents) - 1; i >= 0; i-- {
		info, err := fs.stat(parents[i])
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("unsafe directory or symbolic link")
		}
	}
	return nil
}

func (fs filesystem) open(name string, flags int) (file, error) {
	if fs.client != nil {
		return fs.client.OpenFile(name, flags)
	}
	return openLocal(name, flags)
}

// The version shown for a conflict binds overwrite consent to the contents
// and, where available, the device and inode. SFTP timestamps alone have
// only one-second precision.
type destinationVersion struct {
	Digest        string
	Device, Inode uint64
	ChangeNS      int64 `json:",omitempty"`
}

func (fs filesystem) version(ctx context.Context, name string, before os.FileInfo) (result *destinationVersion, err error) {
	f, err := fs.open(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	stable := func(info os.FileInfo) bool {
		return sameSource(before, info, fs.client != nil) && before.Mode().Perm() == info.Mode().Perm()
	}
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !stable(opened) {
		return nil, errors.New("destination changed while opening")
	}
	h, err := fullDigest(ctx, f, before.Size(), "")
	if err != nil {
		return nil, err
	}
	after, err := fs.stat(name)
	if err != nil {
		return nil, err
	}
	if !stable(after) {
		return nil, errors.New("destination changed during verification")
	}
	v := &destinationVersion{Digest: digest(h)}
	localVersion(opened, v)
	return v, nil
}

func (fs filesystem) conflict(ctx context.Context, r *record) error {
	old, err := fs.stat(r.Destination)
	if errors.Is(err, os.ErrNotExist) {
		r.Replace, r.Existing = false, nil
		r.approved = nil
		return nil
	}
	if err != nil {
		return fs.writeError(err)
	}
	if fs.client != nil {
		return fs.uploadConflict(ctx, r, old)
	}
	var current *destinationVersion
	if old.Mode().IsRegular() {
		current, err = fs.version(ctx, r.Destination, old)
		if err != nil && (networkError(err) || ctx.Err() != nil) {
			return err
		}
	}
	if r.Replace && current != nil && r.Existing != nil && *current == *r.Existing && old.Size() == r.ExistingSize && old.ModTime().Equal(r.ExistingModified) {
		return nil
	}
	changed := r.Replace
	r.ExistingSize, r.ExistingModified, r.Replace, r.Existing = old.Size(), old.ModTime(), false, current
	if changed || current == nil {
		return errors.Join(errConflict, errors.New("destination changed or cannot be verified, review again or rename"))
	}
	return errConflict
}

var errRemoteReplace = fmt.Errorf("remote %w", errConflict)

func (m *Manager) publicationBarrier(ctx context.Context, publish func() error) func() error {
	return func() error {
		if err := publish(); err != nil {
			return err
		}
		return m.flush(ctx)
	}
}

func (fs filesystem) commit(ctx context.Context, r *record, persist func() error, progress func() error) error {
	if fs.client != nil {
		return fs.publishRemote(ctx, r, persist, progress)
	}
	return fs.commitLocal(ctx, r)
}

func digest(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// A v3 ATTRS reply need not carry a size. pkg/sftp exposes a missing
// size as zero, so even matching LSTAT/FSTAT sizes don't prove EOF.
// Only whole-file checks may probe beyond the hashed range. Checkpoint
// prefixes, trailers and ordinary upload payloads keep their own bounds.
func fullDigest(ctx context.Context, f file, size int64, want string) (hash.Hash, error) {
	h, err := prefix(ctx, f, size, want)
	if err == io.EOF {
		// Shorter than the metadata promised, not a lost connection.
		return nil, io.ErrUnexpectedEOF
	}
	if err != nil {
		return nil, err
	}
	if _, remote := f.(*sftp.File); remote {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var extra [1]byte
		n, err := f.ReadAt(extra[:], size)
		if err != nil && err != io.EOF {
			return nil, fmt.Errorf("cannot verify end of remote file: %w", err)
		}
		if n != 0 || err != io.EOF {
			return nil, errors.New("cannot verify remote file size")
		}
	}
	return h, nil
}

// Keep each ReadAt within one pkg/sftp request. Its larger concurrent
// read path treats a short DATA response as EOF instead of filling the
// remainder. Join every outstanding read before hashing or closing.
func readBlock(f file, b []byte, off int64) error {
	const chunk = 32768
	read := func(data []byte, pos int64) error {
		n, err := f.ReadAt(data, pos)
		if n == len(data) && err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrUnexpectedEOF
		}
		return nil
	}
	if len(b) <= chunk {
		return read(b, off)
	}
	var wg sync.WaitGroup
	var errs [4]error
	for i := 0; i < len(b); i += chunk {
		wg.Go(func() { errs[i/chunk] = read(b[i:min(len(b), i+chunk)], off+int64(i)) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func prefix(ctx context.Context, f file, size int64, want string) (hash.Hash, error) {
	h := sha256.New()
	// Overlap at most four bounded READ requests during verification.
	// Payload writes and checkpoint advancement remain strictly sequential.
	block := 32768
	if _, remoteFile := f.(*sftp.File); remoteFile && size >= 4*32768 {
		block *= 4
	}
	buf := make([]byte, block)
	for off := int64(0); off < size; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		chunk := buf[:min(int64(len(buf)), size-off)]
		if err := readBlock(f, chunk, off); err != nil {
			return nil, err
		}
		h.Write(chunk)
		off += int64(len(chunk))
	}
	if want != "" && digest(h) != want {
		return nil, errors.New("content verification failed, restart required")
	}
	return h, nil
}

func (r *record) checkSource(info os.FileInfo) error {
	if !info.Mode().IsRegular() || info.Size() < 0 {
		return errors.New("not a regular file")
	}
	if r.Temp != "" && (info.Size() != r.Size || !info.ModTime().Equal(r.Modified)) {
		return errors.New("source changed, restart required")
	}
	r.Size, r.Modified = info.Size(), info.ModTime()
	return nil
}

// SFTP v3 does not provide an inode. Bind the random exclusive name to
// its owner, private mode and verified contents. Local handles also carry
// device/inode and must never have additional hard links.
type objectID struct {
	Device, Inode uint64
	UID, GID      uint32
}

func identity(info os.FileInfo) (objectID, error) {
	if info.Mode().IsRegular() {
		if id, ok := localIdentity(info); ok {
			return id, nil
		}
		if st, ok := info.Sys().(*sftp.FileStat); ok && info.Mode().Perm() == 0600 {
			return objectID{UID: st.UID, GID: st.GID}, nil
		}
	}
	return objectID{}, errors.New("unsafe partial file type, permissions or link count")
}

func (p Paths) partial(dest, id string) string {
	return p.Join(p.Dir(dest), ".hoptern-"+id+".part")
}

func (r *record) owns(info os.FileInfo) error {
	id, err := identity(info)
	if err != nil {
		return err
	}
	if id != r.Owner || info.Size() < r.Offset {
		return errors.New("partial file replaced or shortened, restart required")
	}
	return nil
}

func (fs filesystem) verify(ctx context.Context, name string, r *record, source bool) error {
	info, err := fs.stat(name)
	if err != nil {
		return err
	}
	if source {
		if err := r.checkSource(info); err != nil {
			return err
		}
	} else if err := r.owns(info); err != nil {
		return err
	}
	size := r.Size
	trailer := !source && fs.client != nil && name == r.Temp && !r.Sealed
	if trailer {
		size += int64(len(r.Nonce))
	}
	if info.Size() != size {
		return errors.New("file size changed during verification")
	}
	f, err := fs.open(name, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	if trailer {
		if err = r.checkTrailer(f); err != nil {
			return err
		}
	}
	_, err = prefix(ctx, f, r.Size, r.Digest)
	return err
}

func (fs filesystem) recoverCommit(ctx context.Context, r *record, persist func() error) (bool, error) {
	if r.Replacement != nil {
		return fs.recoverReplacement(ctx, r, persist)
	}
	if r.Published {
		// The user may have moved the file. Only the private links remain
		// our responsibility, even if the destination no longer exists.
		if err := persist(); err != nil {
			return false, err
		}
		if err := fs.cleanStage(ctx, r); err != nil {
			return false, err
		}
		if err := fs.verify(ctx, r.Destination, r, false); err != nil {
			return false, fmt.Errorf("published destination changed, will not republish: %w", err)
		}
		return true, nil
	}

	// Unlike rename, link leaves the staging name on success. After a
	// lost reply neither its presence nor matching bytes prove ownership
	// of a public name that could already have been moved or replaced.
	if r.LinkCommit {
		return false, errLinkUnconfirmed
	}

	st, err := fs.stat(r.Temp)
	if err == nil {
		if fs.client != nil {
			if err := fs.recoverGuard(ctx, r); err != nil {
				return false, err
			}
			// The staged name remains and no probe needs recovery. A failed
			// verification must allow explicit cancellation or restart.
			if r.Replace {
				r.Committing = false
			}
			if r.Nonce == "" {
				return false, errStage
			}
			if err = fs.privateDir(path.Dir(r.Temp)); err != nil {
				return false, err
			}
			if st.Size() == r.Size {
				// The durable intent predates trailer removal. A complete, sealed
				// payload needs only revalidation and publication, never another write.
				r.Sealed = true
				if err = fs.verify(ctx, r.Temp, r, false); err != nil {
					return false, err
				}
				if !r.Replace && !r.RenameStage {
					if err = fs.verify(ctx, r.Destination, r, false); err == nil {
						if err := fs.markPublished(ctx, r, persist); err != nil {
							return false, err
						}
						return true, nil
					} else if ctx.Err() != nil {
						return false, ctx.Err()
					} else if networkError(err) {
						return false, err
					}
				}
			}
		}
		// The staged object still exists. Repeat all normal checks, including
		// conflict detection, before deciding whether to commit it.
		r.Committing = false
		return false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err = fs.verify(ctx, r.Destination, r, false); err != nil {
		return false, fmt.Errorf("cannot confirm previous commit: %w", err)
	}
	// Legacy .part uploads had no private directory or witness. The
	// missing partial and verified destination complete reconciliation.
	if fs.client != nil && r.Nonce != "" {
		if err := fs.recoverGuard(ctx, r); err != nil {
			return false, err
		}
		if err := fs.markPublished(ctx, r, persist); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (dst filesystem) openPartial(r *record) (file, error) {
	if dst.client != nil {
		if r.Temp != "" {
			return dst.remoteHandle(r)
		}
		f, err := dst.newRemotePartial(r)
		if err == nil {
			r.Digest = digest(sha256.New())
		}
		return f, err
	}
	if r.Temp != "" {
		part, err := dst.stat(r.Temp)
		if err != nil {
			return nil, fmt.Errorf("missing or inaccessible partial file: %w", err)
		}
		if err := r.owns(part); err != nil {
			return nil, err
		}
		if r.Offset == 0 && part.Size() > 0 {
			return nil, errors.New("no confirmed prefix, choose a new name to restart")
		}
		return dst.open(r.Temp, os.O_RDWR)
	}
	temp := Paths(false).partial(r.Destination, newID())
	out, err := dst.open(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, err
	}
	if err = out.Chmod(0600); err == nil {
		var st os.FileInfo
		if st, err = out.Stat(); err == nil {
			r.Owner, err = identity(st)
		}
	}
	if err != nil {
		out.Close()
		return nil, err
	}
	r.Temp, r.Digest = temp, digest(sha256.New())
	return out, nil
}

func (m *Manager) copyFile(ctx context.Context, r *record, src, dst filesystem, info os.FileInfo, publish func() error) error {
	if err := r.checkSource(info); err != nil {
		return err
	}
	if err := dst.conflict(ctx, r); err != nil {
		return err
	}
	in, err := src.open(r.Source, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer func() {
		if in != nil {
			in.Close()
		}
	}()
	opened, err := in.Stat()
	if err != nil {
		return err
	}
	if !sameSource(info, opened, src.client != nil) {
		return errors.New("source changed while opening")
	}
	r.createdHere = r.Temp == ""
	out, err := dst.openPartial(r)
	if err != nil {
		return dst.writeError(err)
	}
	defer func() {
		if out != nil {
			out.Close()
		}
	}()
	st, err := out.Stat()
	if err != nil {
		return err
	}
	if err = r.owns(st); err != nil {
		return err
	}
	h, err := prefix(ctx, in, r.Offset, r.Digest)
	if err != nil {
		return fmt.Errorf("source prefix: %w", err)
	}
	if _, err = prefix(ctx, out, r.Offset, r.Digest); err != nil {
		return fmt.Errorf("partial file prefix: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if dst.client == nil && st.Size() > r.Offset {
		if err = out.Truncate(r.Offset); err != nil {
			return err
		}
	}
	checkpoint := func() error {
		e := publish()
		if !errors.Is(e, errDiscard) {
			return e
		}
		if err := dst.discard(ctx, r, out); err != nil {
			return err
		}
		return errDiscarded
	}
	r.VerifiedOffset = r.Offset
	r.State = Running
	if err = checkpoint(); err != nil {
		return err
	}
	start, base := time.Now(), r.Offset
	buf := make([]byte, 32768)
	for r.Offset < r.Size {
		n, e := m.budget(ctx, int(min(r.Size-r.Offset, int64(len(buf)))))
		if e != nil {
			return e
		}
		if e := readBlock(in, buf[:n], r.Offset); e != nil {
			return e
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		// Cancellation may have arrived during bandwidth admission or the
		// source read. Check it before issuing another payload write.
		if err = checkpoint(); err != nil {
			return err
		}
		if wrote, e := out.WriteAt(buf[:n], r.Offset); e != nil {
			return dst.writeError(e)
		} else if wrote != n {
			return io.ErrShortWrite
		}
		if r.FirstWriteOffset < 0 {
			r.FirstWriteOffset = r.Offset
		}
		h.Write(buf[:n])
		r.Offset += int64(n)
		r.Digest = digest(h)
		if elapsed := time.Since(start); elapsed >= 250*time.Millisecond {
			r.Speed = int64(float64(r.Offset-base) / elapsed.Seconds())
			start, base = time.Now(), r.Offset
		}
		if err = checkpoint(); err != nil {
			return err
		}
	}
	r.State, r.Speed, r.Phase = Verifying, 0, CheckSource
	if err = checkpoint(); err != nil {
		return err
	}
	after, err := in.Stat()
	if err != nil {
		return err
	}
	if !sameSource(info, after, src.client != nil) {
		return errors.New("source changed while reading")
	}
	err = in.Close()
	in = nil
	if err != nil {
		return err
	}
	if f, ok := out.(interface{ Sync() error }); ok && dst.client == nil {
		if err = f.Sync(); err != nil {
			return err
		}
	}
	err = out.Close()
	out = nil
	if err != nil {
		return dst.writeError(err)
	}
	return m.finish(ctx, r, src, dst, publish, info)
}

func (m *Manager) finish(ctx context.Context, r *record, src, dst filesystem, publish func() error, original os.FileInfo) error {
	if r.ExpectedDigest != "" && r.Digest != r.ExpectedDigest {
		return errors.New("editor snapshot changed, cancel and review the local copy")
	}
	var err error
	if err = src.checkParents(r.Source); err != nil {
		return err
	}
	if r.Sealed {
		if err = src.verify(ctx, r.Source, r, true); err != nil {
			return err
		}
		if err = dst.verify(ctx, r.Temp, r, false); err != nil {
			return err
		}
	}
	if err = dst.checkParents(r.Destination); err != nil {
		return err
	}
	if dst.client != nil {
		if err = dst.privateDir(path.Dir(r.Temp)); err != nil {
			return err
		}
	}
	before, err := dst.stat(r.Temp)
	if err != nil {
		return err
	}
	r.Phase = CheckStage
	if err = publish(); err != nil {
		return err
	}
	if err = r.owns(before); err != nil {
		return err
	}
	expected := r.Size
	if dst.client != nil && !r.Sealed {
		expected += int64(len(r.Nonce))
	}
	if before.Size() != expected {
		return errors.New("unexpected staging size")
	}
	if err = dst.conflict(ctx, r); err != nil {
		return err
	}
	r.Committing, r.Phase = true, Publish
	if err = publish(); err != nil {
		return err
	}
	if err = m.flush(ctx); err != nil {
		return fmt.Errorf("cannot save commit intent: %w", err)
	}
	if err = dst.checkParents(r.Destination); err != nil {
		return err
	}
	info, err := src.stat(r.Source)
	if err != nil {
		return err
	}
	if !sameSource(original, info, src.client != nil) {
		return errors.New("source changed before publication")
	}
	if err = r.checkSource(info); err != nil {
		return err
	}
	st, err := dst.stat(r.Temp)
	if err != nil {
		return err
	}
	if err = r.owns(st); err != nil {
		return err
	}
	if st.Size() != before.Size() || !st.ModTime().Equal(before.ModTime()) {
		return errors.New("partial file changed before commit")
	}
	if dst.client != nil && !r.Sealed {
		if err = dst.seal(ctx, r); err != nil {
			return dst.writeError(err)
		}
	}
	if err = dst.conflict(ctx, r); err != nil {
		r.Committing = false
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return dst.commit(ctx, r, func() error {
		if r.Published {
			r.Phase = CheckPublished
		}
		return m.publicationBarrier(ctx, publish)()
	}, publish)
}
