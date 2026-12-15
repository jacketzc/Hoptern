package netprobe

import (
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"runtime"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	block = 32 << 10
	size  = 4<<20 + 19
	cut   = 1<<20 + 7
)

type identity struct {
	profile, endpoint, user, pin, direction, src, dst, stage string
}
type checkpoint struct {
	id                   identity
	bytes, mtime, offset int64
	prefix               [32]byte
}
type reader interface {
	io.ReaderAt
	Stat() (os.FileInfo, error)
	Close() error
}
type writer interface {
	io.WriterAt
	Close() error
}
type transfer struct {
	id       identity
	src, tmp reader
	out      writer
	buf      []byte
	rename   func() error
}

func (a *transfer) copyRange(start, end int64) error {
	for off := start; off < end; {
		p := a.buf[:min(end-off, block)]
		n, err := a.src.ReadAt(p, off)
		if err != nil {
			return err
		}
		if n != len(p) {
			return io.ErrUnexpectedEOF
		}
		n, err = a.out.WriteAt(p, off)
		if err != nil {
			return err
		}
		if n != len(p) {
			return io.ErrShortWrite
		}
		off += int64(n)
	}
	return nil
}
func (a *transfer) digest(r io.ReaderAt, n int64) ([32]byte, error) {
	h := sha256.New()
	count, err := io.CopyBuffer(h, io.NewSectionReader(r, 0, n), a.buf)
	if err == nil && count != n {
		err = io.ErrUnexpectedEOF
	}
	return [32]byte(h.Sum(nil)), err
}

var (
	wrongID = errors.New("identity")
	changed = errors.New("source attributes")
	length  = errors.New("stage length")
	corrupt = errors.New("digest")
)

func (a *transfer) validate(cp checkpoint, n int64, want [32]byte) error {
	if cp.id != a.id {
		return wrongID
	}
	fi, err := a.src.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() != cp.bytes || fi.ModTime().Unix() != cp.mtime {
		return changed
	}
	fi, err = a.tmp.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() != n || n <= 0 || n > cp.bytes {
		return length
	}
	for _, r := range []reader{a.src, a.tmp} {
		sum, err := a.digest(r, n)
		if err != nil {
			return err
		}
		if sum != want {
			return corrupt
		}
	}
	return nil
}

func (a *transfer) resume(cp checkpoint) error { return a.validate(cp, cp.offset, cp.prefix) }

func (a *transfer) commit(cp checkpoint, want [32]byte) error {
	if err := a.validate(cp, cp.bytes, want); err != nil {
		return err
	}
	if err := a.tmp.Close(); err != nil {
		return err
	}
	return a.rename()
}

func TestV15(t *testing.T) {
	k := newKeys(t)
	for _, direction := range []string{"upload", "download"} {
		t.Run(direction, func(t *testing.T) {
			upload := direction == "upload"
			local, remote := tempDisk(t), tempDisk(t)
			src, dst := local, remote
			if !upload {
				src, dst = remote, local
			}
			buf := make([]byte, block)
			seed := rand.NewChaCha8([32]byte{15})
			raw, err := src.OpenFile(source, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
			check(t, err)
			defer raw.Close()
			h := sha256.New()
			_, err = io.CopyBuffer(io.MultiWriter(raw, h), io.LimitReader(seed, size), buf)
			check(t, err)
			want := [32]byte(h.Sum(nil))
			part, err := dst.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
			check(t, err)
			defer part.Close()

			l := listen(t)
			open := func() *link {
				c, s := k.configs()
				x, err := handshake(t, l, c, s)
				check(t, err)
				return x
			}
			setup := func(x *link) *transfer {
				f := files(t, x, remote)
				a := &transfer{buf: buf, id: identity{"profile1", x.client.RemoteAddr().String(), x.client.User(), ssh.FingerprintSHA256(k.host.PublicKey()), direction, source, final, partial}}
				if upload {
					a.src, err = local.Open(source)
					check(t, err)
					a.tmp, err = f.Open(partial)
					check(t, err)
					a.out, err = f.OpenFile(partial, os.O_WRONLY)
					check(t, err)
					a.rename = func() error { return f.Rename(partial, final) }
				} else {
					a.src, err = f.Open(source)
					check(t, err)
					a.tmp, err = local.Open(partial)
					check(t, err)
					a.out, err = local.OpenFile(partial, os.O_WRONLY, 0)
					check(t, err)
					a.rename = local.publish
				}
				t.Cleanup(func() { a.src.Close(); a.tmp.Close(); a.out.Close() })
				return a
			}
			ui, x := open(), open()
			interactive(t, ui)()
			t.Logf("file transport %+v", x.client.Conn.(ssh.AlgorithmsConnMetadata).Algorithms())
			a := setup(x)
			info, err := a.src.Stat()
			check(t, err)
			cp := checkpoint{id: a.id, bytes: info.Size(), mtime: info.ModTime().Unix(), offset: cut}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			check(t, a.copyRange(0, block))
			elapsed := time.Since(start)
			check(t, ui.wire.Close())
			ui.client.Wait()
			start = time.Now()
			check(t, a.copyRange(block, cut))
			elapsed += time.Since(start)
			cp.prefix, err = a.digest(a.src, cut)
			check(t, err)
			check(t, a.resume(cp))
			check(t, x.wire.Close())
			x.client.Wait()
			if err := a.copyRange(cut, cut+block); err == nil {
				t.Fatal("copy survived file transport loss")
			}
			a.src.Close()
			a.tmp.Close()
			a.out.Close()
			a = setup(open())
			check(t, a.resume(cp))
			reject := func(got, want error) {
				t.Helper()
				if !errors.Is(got, want) {
					t.Fatalf("wanted %v, got %v", want, got)
				}
			}
			bad := cp
			bad.id.pin = "different"
			reject(a.resume(bad), wrongID)
			bad = cp
			bad.id.stage = "other"
			reject(a.resume(bad), wrongID)
			bad = cp
			bad.id.user = "other"
			reject(a.resume(bad), wrongID)
			bad = cp
			bad.id.endpoint = "other"
			reject(a.resume(bad), wrongID)
			bad = cp
			bad.offset++
			reject(a.resume(bad), length)
			ts := info.ModTime()
			check(t, src.Chtimes(source, ts, ts.Add(time.Hour)))
			reject(a.resume(cp), changed)
			check(t, src.Chtimes(source, ts, ts))
			flip := func(f *os.File, off int64) {
				p := []byte{0}
				_, err := f.ReadAt(p, off)
				check(t, err)
				p[0] ^= 1
				_, err = f.WriteAt(p, off)
				check(t, err)
			}
			flip(part, cut-1)
			reject(a.resume(cp), corrupt)
			flip(part, cut-1)
			flip(raw, 0)
			check(t, src.Chtimes(source, ts, ts))
			reject(a.resume(cp), corrupt)
			flip(raw, 0)
			check(t, src.Chtimes(source, ts, ts))
			check(t, a.resume(cp))
			start = time.Now()
			check(t, a.copyRange(cp.offset, cp.bytes))
			elapsed += time.Since(start)
			check(t, a.out.Close())
			runtime.ReadMemStats(&after)
			flip(raw, size-1)
			check(t, src.Chtimes(source, ts, ts))
			reject(a.commit(cp, want), corrupt)
			flip(raw, size-1)
			check(t, src.Chtimes(source, ts, ts))
			flip(part, size-1)
			reject(a.commit(cp, want), corrupt)
			flip(part, size-1)
			check(t, part.Close())
			// Model a competing creator. The probe never deletes this file to retry.
			check(t, dst.WriteFile(final, []byte("occupied"), 0600))
			if err := a.commit(cp, want); err == nil {
				t.Fatal("overwrote existing file")
			}
			b, err := dst.ReadFile(final)
			check(t, err)
			if string(b) != "occupied" {
				t.Fatal("changed existing file")
			}
			// Fixture owner withdraws the conflict; re-open and re-validate.
			check(t, dst.Rename(final, "preserved"))
			a = setup(open())
			check(t, a.out.Close())
			check(t, a.commit(cp, want))
			if _, err := dst.Stat(partial); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("stage still present")
			}
			result, err := dst.Open(final)
			check(t, err)
			defer result.Close()
			fi, err := result.Stat()
			check(t, err)
			got, err := a.digest(result, size)
			check(t, err)
			if fi.Size() != size || got != want {
				t.Fatal("published content mismatch")
			}
			t.Logf("offset=%d prefix=%x bytes=%d source=final SHA256=%x", cp.offset, cp.prefix, size, got)
			t.Logf("refused pin/user/endpoint, stage ID, length, mtime, both prefixes and tails, occupied target; buffer=%d copy=%s %.2f MiB/s HeapAlloc=%d->%d", block, elapsed, float64(size)/(1<<20)/elapsed.Seconds(), before.HeapAlloc, after.HeapAlloc)
		})
	}
}
