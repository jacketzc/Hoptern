package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"golang.org/x/sys/unix"
)

func testTransfers(t *testing.T, dir string) *transfer.Manager {
	t.Helper()
	pool := remote.NewFilePool(dir)
	t.Cleanup(pool.Close)
	m, err := transfer.New(dir, func(ctx context.Context, target remote.Target) (transfer.Lease, error) {
		session, err := pool.Open(ctx, target, remote.Prompts{})
		return transfer.Lease(session), err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := m.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return m
}

func waitFileCheckpoint(t *testing.T, dir string) transfer.Task {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(dir, "transfers", "tasks.json"))
		var snapshot struct{ Records []transfer.Task }
		if err == nil && json.Unmarshal(b, &snapshot) == nil && len(snapshot.Records) == 1 {
			j := snapshot.Records[0]
			if j.Offset >= 256*1024 && j.Offset < j.Size {
				return j
			}
		}
	}
	t.Fatal("no nonzero checkpoint")
	return transfer.Task{}
}

// Run a real second process so recovery cannot rely on live Go state or a
// clean shutdown flush. Its server and temporary directories belong to parent.
func TestFileCrashChild(t *testing.T) {
	if os.Getenv("HOPTERN_CHECKPOINT_CHILD") != "1" {
		t.Skip("subprocess only")
	}
	var req transfer.Request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		t.Fatal(err)
	}
	m := testTransfers(t, ".")
	m.SetLimit(512 * 1024)
	if err := m.Enqueue([]transfer.Request{req}); err != nil {
		t.Fatal(err)
	}
	waitFileCheckpoint(t, ".")
	os.Exit(77)
}

func TestFileResume(t *testing.T) {
	for _, scenario := range []string{"network", "crash", "quit"} {
		for _, direction := range []string{"upload", "download"} {
			t.Run(scenario+"/"+direction, func(t *testing.T) {
				dir := t.TempDir()
				peer := loopbackFiles(t, dir)
				req := transfer.Request{Target: destination(profile.Data{}, peer.Profile), Upload: direction == "upload", Source: filepath.Join(t.TempDir(), "data"), Destination: filepath.Join(peer.root, "data")}
				if !req.Upload {
					req.Source, req.Destination = req.Destination, req.Source
				}
				data := make([]byte, meterSize)
				rand.Read(data)
				if err := os.WriteFile(req.Source, data, 0600); err != nil {
					t.Fatal(err)
				}
				fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
				if err != nil {
					t.Fatal(err)
				}
				defer unix.Close(fd)
				if _, err := unix.InotifyAddWatch(fd, filepath.Dir(req.Destination), unix.IN_MOVED_TO|unix.IN_CREATE); err != nil {
					t.Fatal(err)
				}
				var m *transfer.Manager
				if scenario == "crash" {
					cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestFileCrashChild$")
					cmd.Dir = dir
					cmd.Env = append(os.Environ(), "HOPTERN_CHECKPOINT_CHILD=1")
					stdin, err := cmd.StdinPipe()
					if err != nil {
						t.Fatal(err)
					}
					if err := cmd.Start(); err != nil {
						t.Fatal(err)
					}
					if err := json.NewEncoder(stdin).Encode(req); err != nil {
						t.Fatal(err)
					}
					stdin.Close()
					if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 77 {
						t.Fatalf("checkpoint child: %v", err)
					}
				} else {
					m = testTransfers(t, dir)
					m.SetLimit(512 * 1024)
					if err := m.Enqueue([]transfer.Request{req}); err != nil {
						t.Fatal(err)
					}
				}
				checkpoint := waitFileCheckpoint(t, dir)
				old := peer.socket.Load()
				if old == nil {
					t.Fatal("no SSH transport")
				}
				// Attach only to the next subsystem so pre-interruption bytes
				// cannot mask a restart from offset zero.
				resumed := &fileMeter{}
				peer.meter.Store(resumed)
				switch scenario {
				case "network":
					if err := (*old).Close(); err != nil {
						t.Fatal(err)
					}
				case "quit":
					if err := m.Close(t.Context()); err != nil {
						t.Fatal(err)
					}
					checkpoint = waitFileCheckpoint(t, dir)
				}
				if scenario != "network" {
					m = testTransfers(t, dir)
					time.Sleep(200 * time.Millisecond)
					jobs := m.Snapshot()
					if len(jobs) != 1 || jobs[0].ID != checkpoint.ID || jobs[0].Offset != checkpoint.Offset || peer.socket.Load() != old || jobs[0].State == transfer.Running {
						t.Fatal("restart lost checkpoint or connected without consent")
					}
					m.Reconnect(req.Target)
				}
				m.SetLimit(0)
				for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
					j := m.Snapshot()[0]
					if j.State == transfer.Failed || j.State == transfer.Conflict {
						t.Fatalf("resume failed %s: %s", j.State, j.Reason)
					}
					if j.State != transfer.Completed {
						continue
					}
					if peer.socket.Load() == old || peer.sessions.Load() != 2 || j.ID != checkpoint.ID || j.VerifiedOffset < checkpoint.Offset || j.VerifiedOffset >= j.Size || j.FirstWriteOffset != j.VerifiedOffset {
						t.Fatalf("invalid resume: checkpoint=%d verified=%d firstWrite=%d sessions=%d", checkpoint.Offset, j.VerifiedOffset, j.FirstWriteOffset, peer.sessions.Load())
					}
					if j.Offset != int64(len(data)) || j.Size != j.Offset || j.VerifiedOffset <= 0 {
						t.Fatal("inconsistent final progress")
					}
					resumed.Lock()
					first, written, read := resumed.firstWrite, resumed.payloadWrite, resumed.payloadRead
					prefixRead := resumed.readBeforeWrite
					resumed.Unlock()
					if req.Upload && (first != j.VerifiedOffset || int64(written) != j.Size-first || int64(prefixRead) < j.VerifiedOffset) {
						t.Fatalf("unexpected resumed SFTP traffic: verified=%d first=%d written=%d prefixRead=%d", j.VerifiedOffset, first, written, prefixRead)
					}
					if !req.Upload && (written != 0 || int64(read) < j.Size) {
						t.Fatalf("expected source prefix and remaining data: read=%d written=%d", read, written)
					}
					got, err := os.ReadFile(req.Destination)
					if err != nil || len(got) != len(data) || sha256.Sum256(got) != sha256.Sum256(data) {
						t.Fatal("content mismatch")
					}
					var events [4096]byte
					n, err := unix.Read(fd, events[:])
					// Count destination events for either creation or rename.
					if err != nil {
						t.Fatal(err)
					}
					commits := 0
					for pos := 0; pos < n; {
						size := int(binary.NativeEndian.Uint32(events[pos+12:]))
						pos += unix.SizeofInotifyEvent
						if string(bytes.TrimRight(events[pos:pos+size], "\x00")) == "data" {
							commits++
						}
						pos += size
					}
					if commits != 1 {
						t.Fatalf("final name published %d times", commits)
					}
					t.Logf("id=%s SSH=1→2 saved=%d verified=%d firstWrite=%d size=%d commits=1 sha256=%x", j.ID, checkpoint.Offset, j.VerifiedOffset, j.FirstWriteOffset, len(got), sha256.Sum256(got))
					return
				}
				t.Fatal("resume timed out", m.Snapshot()[0].State)
			})
		}
	}
}
