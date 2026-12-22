//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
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
