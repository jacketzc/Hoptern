package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/pkg/sftp"
)

// Interpose on SSH_FXP_ATTRS on the wire, so both LSTAT and FSTAT go
// through the real v3 decoder. Only the eight-byte target is affected.
type uploadSizeReader struct {
	io.Reader
	pending   []byte
	size      int64
	refuseEOF bool
	rewritten *atomic.Int32
}

func (r *uploadSizeReader) Read(p []byte) (int, error) {
	if len(r.pending) == 0 {
		var header [4]byte
		if _, err := io.ReadFull(r.Reader, header[:]); err != nil {
			return 0, err
		}
		order := binary.BigEndian
		n := order.Uint32(header[:])
		if n == 0 || n > 1<<20 {
			return 0, io.ErrUnexpectedEOF
		}
		packet := make([]byte, 4+n)
		copy(packet, header[:])
		if _, err := io.ReadFull(r.Reader, packet[4:]); err != nil {
			return 0, err
		}
		if r.refuseEOF && n >= 9 && packet[4] == 101 && order.Uint32(packet[9:]) == 1 {
			// Refuse the EOF probe with SSH_FX_PERMISSION_DENIED.
			order.PutUint32(packet[9:], 3)
			r.rewritten.Add(1)
		} else if !r.refuseEOF && n >= 17 && packet[4] == 105 && order.Uint32(packet[9:])&1 != 0 && order.Uint64(packet[13:]) == 8 {
			r.rewritten.Add(1)
			if r.size < 0 {
				order.PutUint32(packet, n-8)
				order.PutUint32(packet[9:], order.Uint32(packet[9:])&^1)
				packet = append(packet[:13], packet[21:]...)
			} else {
				order.PutUint64(packet[13:], uint64(r.size))
			}
		}
		r.pending = packet
	}
	count := copy(p, r.pending)
	r.pending = r.pending[count:]
	return count, nil
}

func TestUploadContentBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
	}{{"missing", -1}, {"understated", 4}, {"overstated", 9}, {"probe refused", 8}, {"empty", 0}, {"grew after review", -1}} {
		t.Run(tc.name, func(t *testing.T) {
			s, r, c := replacementFixture(t)
			if tc.name == "empty" || tc.name == "grew after review" {
				putReplacement(t, c, r.Destination, "")
			}
			var rewrites atomic.Int32
			acquire := func(ctx context.Context, target remote.Target) (Lease, error) {
				return s.connect(func(responses io.Reader) io.Reader {
					return &uploadSizeReader{Reader: responses, size: tc.size, refuseEOF: tc.name == "probe refused", rewritten: &rewrites}
				})
			}
			m := queue(t, t.TempDir(), acquire)
			must(t, m.Enqueue([]Request{r}))
			j := await(t, m, 0, state(Conflict))
			if tc.name == "empty" {
				approveReplacement(t, m, j, false)
				await(t, m, 0, state(Completed))
				checkReplacement(t, c, r.Destination, "payload")
				return
			}
			if tc.name == "grew after review" {
				checked := reviewReplacement(t, m, j)
				putReplacement(t, c, r.Destination, "modified")
				must(t, m.Action(j.ID, "overwrite", checked.ReviewID, true))
				await(t, m, 0, state(Failed))
				if rewrites.Load() < 2 || s.calls.Load() != 0 {
					t.Fatal("did not reject hidden growth")
				}
				checkReplacement(t, c, r.Destination, "modified")
				return
			}
			ch, err := m.ReviewUpload(j.ID)
			must(t, err)
			checked := <-ch
			if rewrites.Load() == 0 || tc.name != "probe refused" && rewrites.Load() < 3 {
				t.Fatal("response fixture not exercised")
			}
			if checked.ReviewID != "" {
				putReplacement(t, c, r.Destination, "origDIFF")
				must(t, m.Action(j.ID, "overwrite", checked.ReviewID, false))
				await(t, m, 0, func(j Task) bool { return !active(j.State) })
				t.Fatalf("trusted partial digest, replacements=%d", s.calls.Load())
			}
			if s.calls.Load() != 0 || checked.State != Failed {
				t.Fatal("unverified review did not stop", checked.State)
			}
			checkReplacement(t, c, r.Destination, "original")
		})
	}
}

// Freeze the pre-overwrite v1 JSON layout and checksum independently of
// today's Task and record. Use only disposable request paths and identities.
func writeLegacyUploadConflict(t *testing.T, dir string, r Request) {
	t.Helper()
	req, err := json.Marshal(r)
	must(t, err)
	item := fmt.Sprintf(`%s,"ID":"%s","Batch":"%s","Parent":"","State":"conflict","Reason":"destination exists\nsafe remote replacement unavailable, rename or skip","Size":7,"Offset":0,"Speed":0,"ExistingSize":5,"Modified":"2026-01-01T12:00:00Z","ExistingModified":"2026-01-01T12:00:00Z","Directory":false,"VerifiedOffset":-1,"FirstWriteOffset":-1,"Temp":"","Digest":"","Route":"%s","Replace":false,"Committing":false,"Owner":{"Device":0,"Inode":0,"UID":0,"GID":0},"Scanned":false,"PausedBy":"","Policy":""}`, req[:len(req)-1], newID(), newID(), fingerprint(r.Target))
	const body = `{"Version":1,"Limit":0,"Records":[%s],"Checksum":"%s"}`
	checksum := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf(body, item, ""))))
	must(t, os.Mkdir(filepath.Join(dir, "transfers"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, "transfers", "tasks.json"), []byte(fmt.Sprintf(body, item, checksum)), 0600))
}

func TestUploadLegacyConflict(t *testing.T) {
	for _, kind := range []string{"regular", "manual", "unsupported", "symlink", "missing", "wrong key"} {
		t.Run(kind, func(t *testing.T) {
			s, r, c := replacementFixture(t)
			switch kind {
			case "unsupported":
				must(t, sftp.SetSFTPExtensions())
				defer sftp.SetSFTPExtensions("hardlink@openssh.com", "posix-rename@openssh.com", "statvfs@openssh.com")
			case "symlink":
				must(t, c.Rename(r.Destination, "/real"))
				must(t, c.Symlink("/real", r.Destination))
			case "missing":
				must(t, c.Remove(r.Destination))
			case "wrong key":
				r.HostKey = "prior"
			}
			dir := t.TempDir()
			writeLegacyUploadConflict(t, dir, r)
			var calls atomic.Int32
			acquire := func(ctx context.Context, target remote.Target) (Lease, error) {
				calls.Add(1)
				return s.acquire(ctx, target)
			}
			m := queue(t, dir, acquire)
			m.RestoreTargets(map[string]remote.Target{r.Target.ID: r.Target})
			j := m.Snapshot()[0]
			if j.State != Conflict || !j.RecheckUpload || j.CanOverwrite || calls.Load() != 0 || m.Action(j.ID, "overwrite", "", true) == nil {
				t.Fatal("legacy authorization during load")
			}
			var got Task
			if kind == "manual" {
				// The user can quit before connecting, then recheck just
				// this saved conflict without resuming the whole host.
				shutdown(t, m)
				m = queue(t, dir, acquire)
				if !m.Authorize(j.ID, r.Target) {
					t.Fatal("could not bind saved route")
				}
				ch, err := m.ReviewUpload(j.ID)
				must(t, err)
				got = <-ch
			} else {
				m.Reconnect(r.Target)
				got = await(t, m, 0, func(task Task) bool { return !active(task.State) })
			}
			if got.PromptUpload {
				t.Fatal("metadata refresh reopened a restored conflict")
			}
			m.mu.Lock()
			refreshed := m.jobs[0].record
			m.mu.Unlock()
			if calls.Load() != 1 || s.calls.Load() != 0 || got.ReviewID != "" || refreshed.review != nil || refreshed.approved != nil ||
				!refreshed.ReviewRequired || refreshed.Replace || refreshed.Policy != "" || refreshed.Temp != "" {
				t.Fatal("expected only a metadata check", calls.Load(), got.State)
			}
			if kind == "missing" {
				if _, err := c.Lstat(r.Destination); got.State != Failed || !os.IsNotExist(err) {
					t.Fatal("refresh published a missing file")
				}
				return
			}
			checkReplacement(t, c, r.Destination, "original")
			if kind != "regular" && kind != "manual" {
				if got.CanOverwrite || got.UploadUnavailable != (kind == "unsupported") {
					t.Fatal("wrong eligibility", got.State)
				}
				return
			}
			if got.State != Conflict || got.RecheckUpload || !got.CanOverwrite || got.ExistingSize != 8 || got.ExistingModified.Equal(j.ExistingModified) {
				t.Fatal("stale metadata")
			}
			approveReplacement(t, m, got, false)
			await(t, m, 0, state(Completed))
			checkReplacement(t, c, r.Destination, "payload")
		})
	}
}
