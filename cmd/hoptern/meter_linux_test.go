//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
)

func TestFileTraffic(t *testing.T) {
	data := bytes.Repeat([]byte("Hoptern!"), meterSize/8)
	for _, direction := range []string{"upload", "download"} {
		t.Run(direction, func(t *testing.T) {
			dir := t.TempDir()
			peer := loopbackFiles(t, dir)
			req := transfer.Request{Target: destination(profile.Data{}, peer.Profile), Upload: direction == "upload", Source: filepath.Join(t.TempDir(), "data"), Destination: filepath.Join(peer.root, "data")}
			if !req.Upload {
				req.Source, req.Destination = req.Destination, req.Source
			}
			if err := os.WriteFile(req.Source, data, 0600); err != nil {
				t.Fatal(err)
			}
			meter := &fileMeter{}
			peer.meter.Store(meter)
			q := testTransfers(t, dir)
			if err := q.Enqueue([]transfer.Request{req}); err != nil {
				t.Fatal(err)
			}
			for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				j := q.Snapshot()[0]
				if j.State == transfer.Failed {
					t.Fatal(j.Reason)
				}
				if j.State != transfer.Completed {
					continue
				}
				meter.Lock()
				read, write := meter.payloadRead, meter.payloadWrite
				markerRead, markerWrite := meter.markerRead, meter.markerWrite
				meter.Unlock()
				wantRead, wantWrite := meterSize, 0
				local, remoteName := req.Destination, req.Source
				if req.Upload {
					wantRead, wantWrite = 0, meterSize
					local, remoteName = req.Source, req.Destination
				}
				t.Logf("%s payloadRead=%d payloadWrite=%d verifyRead=%d markerRead=%d markerWrite=%d totalRead=%d totalWrite=%d",
					direction, min(read, wantRead), write, max(0, read-wantRead), markerRead, markerWrite, read+markerRead, write+markerWrite)
				if peer.sessions.Load() != 1 || read != wantRead || write != wantWrite || markerRead > 128 || markerWrite > 32 ||
					!req.Upload && (markerRead != 0 || markerWrite != 0) {
					t.Fatal("expected exactly one payload pass and bounded staging metadata")
				}

				// Acceptance and user-requested verification are outside normal traffic.
				checkFileComparison(t, dir, peer, req, local, remoteName, data)
				return
			}
			t.Fatal("transfer did not finish")
		})
	}
}

func checkFileComparison(t *testing.T, dir string, peer *filePeer, req transfer.Request, local, remoteName string, data []byte) {
	t.Helper()
	got, err := os.ReadFile(req.Destination)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("payload mismatch", err)
	}
	t.Logf("size=%d sha256=%x", len(got), sha256.Sum256(got))
	compare := &fileMeter{}
	peer.meter.Store(compare)
	pool := remote.NewFilePool(dir)
	defer pool.Close()
	session, err := pool.Open(t.Context(), req.Target, remote.Prompts{})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Release()
	if same, err := transfer.CompareSHA256(t.Context(), session.Client, local, remoteName); err != nil || !same {
		t.Fatal("identical files", err)
	}
	compare.Lock()
	read, write := compare.payloadRead+compare.markerRead, compare.payloadWrite+compare.markerWrite
	compare.Unlock()
	t.Logf("manual SHA-256 remoteRead=%d remoteWrite=%d", read, write)
	if read != meterSize || write != 0 {
		t.Fatal("comparison must read the full remote file once without writing")
	}
	got[len(got)-1] ^= 1
	if err := os.WriteFile(local, got, 0600); err != nil {
		t.Fatal(err)
	}
	if same, err := transfer.CompareSHA256(t.Context(), session.Client, local, remoteName); err != nil || same {
		t.Fatal("same-size mismatch", err)
	}
	if _, err := transfer.CompareSHA256(t.Context(), session.Client, local, remoteName+".absent"); err == nil {
		t.Fatal("missing remote file must report failure")
	}
}

func TestMoveTraffic(t *testing.T) {
	for _, tc := range []struct {
		name       string
		extensions []string
		wantRead   int
	}{
		{"both", []string{"hardlink@openssh.com", "posix-rename@openssh.com"}, 0},
		{"hardlink-only", []string{"hardlink@openssh.com"}, 4 * meterSize},
		{"standard", []string{"posix-rename@openssh.com"}, 0},
		{"OpenSSH", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.extensions != nil {
				if err := sftp.SetSFTPExtensions(tc.extensions...); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := sftp.SetSFTPExtensions("hardlink@openssh.com", "posix-rename@openssh.com", "statvfs@openssh.com"); err != nil {
						t.Error(err)
					}
				})
			} else if _, err := os.Stat("/usr/lib/openssh/sftp-server"); err != nil {
				t.Skip("needs OpenSSH sftp-server")
			}
			measureMove(t, tc.name == "OpenSSH", tc.name != "standard", tc.wantRead)
		})
	}
}

func measureMove(t *testing.T, openssh, links bool, wantRead int) {
	dir := t.TempDir()
	peer := loopbackFiles(t, dir)
	peer.openSSH.Store(openssh)
	meter := &fileMeter{}
	peer.meter.Store(meter)
	pool := remote.NewFilePool(dir)
	defer pool.Close()
	s, err := pool.Open(t.Context(), destination(profile.Data{}, peer.Profile), remote.Prompts{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	src := filepath.Join(peer.root, "source")
	if err := os.WriteFile(src, make([]byte, meterSize), 0600); err != nil {
		t.Fatal(err)
	}
	if remote.SupportsHardlink(s.Client) != links {
		t.Fatal("unexpected hard-link negotiation")
	}
	info, err := s.Client.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := moveFile(t.Context(), s.Client, fileEntry{info, src}, src+".new"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(peer.root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "source.new" {
		t.Fatal("unexpected files after move", entries, err)
	}
	meter.Lock()
	defer meter.Unlock()
	t.Logf("move size=%d read=%d write=%d", meterSize, meter.payloadRead, meter.payloadWrite)
	if meter.payloadRead != wantRead || meter.payloadWrite != 0 {
		t.Fatal("unexpected validation traffic")
	}
}

// A content comparison alone cannot distinguish a new inode containing
// identical bytes. Swap the source between the two identity checks.
func TestMoveProofRejectsCloneAfterClaim(t *testing.T) {
	dir := t.TempDir()
	c := browserSFTP(t, dir)
	src, dst := filepath.Join(dir, "file"), filepath.Join(dir, "dest")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(src, []byte("same"), 0600))
	must(os.Link(src, dst))
	st, err := c.Lstat(src)
	must(err)
	e := fileEntry{st, src}
	proof, err := newMoveProof(c, dir)
	must(err)
	if !proof.posix {
		t.Fatal("identity checks not active")
	}
	must(proof.verify(t.Context(), e, dst))
	must(os.Rename(src, src+".old"))
	must(os.WriteFile(src, []byte("same"), 0600))
	must(os.Chtimes(src, st.ModTime(), st.ModTime()))
	replacement, err := os.Stat(src)
	must(err)
	if !errors.Is(proof.retireMoveSource(t.Context(), e, dst), errStaleEntry) {
		t.Fatal("accepted identical replacement")
	}
	now, err := os.Stat(src)
	must(err)
	if !os.SameFile(replacement, now) {
		t.Fatal("lost replacement")
	}
	final, err := os.Stat(dst)
	must(err)
	if os.SameFile(replacement, final) {
		t.Fatal("overwrote destination")
	}
}
