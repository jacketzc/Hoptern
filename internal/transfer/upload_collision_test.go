package transfer

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
)

// Hold the first worker so selected siblings are paused before their first
// lease. They still own their destination names while paused.
func pauseUploads(t *testing.T, acquire Acquire, batch []Request, indices ...int) *Manager {
	t.Helper()
	start := make(chan struct{})
	m := queue(t, t.TempDir(), func(ctx context.Context, target remote.Target) (Lease, error) {
		select {
		case <-ctx.Done():
			return Lease{}, ctx.Err()
		case <-start:
		}
		return acquire(ctx, target)
	})
	m.SetConcurrency(1, 1)
	must(t, m.Enqueue(batch))
	jobs := m.Snapshot()
	for _, idx := range indices {
		must(t, m.Action(jobs[idx].ID, "pause", "", false))
	}
	close(start)
	return m
}

func TestUploadRenamePausedDestination(t *testing.T) {
	s, a, c := replacementFixture(t)
	b := request(t, true, []byte("second"))
	b.Destination = "/vacant"
	third := a
	third.Destination = "/third"
	putReplacement(t, c, third.Destination, "old")
	m := pauseUploads(t, s.acquire, []Request{a, b, third}, 1)
	first := await(t, m, 0, state(Conflict))
	last := await(t, m, 2, state(Conflict))
	if err := m.Action(first.ID, "rename", "vacant", false); err == nil {
		await(t, m, 0, state(Completed))
		checkReplacement(t, c, b.Destination, "payload")
		t.Error("renamed onto a paused upload")
	} else {
		if m.Snapshot()[0].Destination != a.Destination {
			t.Fatal("rejected rename changed path")
		}
		must(t, m.Action(first.ID, "rename", "available", false))
		await(t, m, 0, state(Completed))
	}
	approveReplacement(t, m, last, true)
	await(t, m, 2, state(Completed))
	must(t, m.Action(m.Snapshot()[1].ID, "resume", "", false))
	await(t, m, 1, state(Completed))
	if s.calls.Load() != 1 {
		t.Fatalf("batch displaced another upload, got %d replacements", s.calls.Load())
	}
	checkReplacement(t, c, "/available", "payload")
	checkReplacement(t, c, b.Destination, "second")
}

func TestUploadReservedByEarlierBatch(t *testing.T) {
	s, first, c := replacementFixture(t)
	must(t, c.Mkdir("/tree"))
	pending := first
	pending.Destination = "/tree/child"
	m := pauseUploads(t, s.acquire, []Request{pending}, 0)
	dir, other := first, first
	dir.Source, dir.SourceDir, dir.Destination = t.TempDir(), true, "/tree"
	must(t, os.WriteFile(filepath.Join(dir.Source, "child"), []byte("scanned"), 0600))
	other.Destination = "/tree/other"
	putReplacement(t, c, other.Destination, "old")
	must(t, m.Enqueue([]Request{other}))
	j := await(t, m, 1, state(Conflict))
	if m.Action(j.ID, "rename", "child", false) == nil {
		t.Fatal("rename took another batch's pending destination")
	}
	must(t, m.Enqueue([]Request{dir}))
	child := await(t, m, 3, func(j Task) bool { return !active(j.State) })
	if child.State != Conflict || !child.NameConflict || child.CanOverwrite {
		t.Fatal("scan took another batch's pending destination")
	}
	if _, err := c.Lstat(pending.Destination); !os.IsNotExist(err) {
		t.Fatal("unexpected publication", err)
	}
	must(t, m.Action(m.Snapshot()[0].ID, "resume", "", false))
	await(t, m, 0, state(Completed))
	checkReplacement(t, c, pending.Destination, "payload")
}

func TestUploadRenameDuringReviewAndCommit(t *testing.T) {
	for _, phase := range []string{"review", "commit"} {
		t.Run(phase, func(t *testing.T) {
			s, r, c := replacementFixture(t)
			other := r
			other.Destination = "/other"
			putReplacement(t, c, other.Destination, "old")
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			block := func() { close(entered); <-release }
			var review atomic.Bool
			if phase == "commit" {
				s.before = block
			}
			m := queue(t, t.TempDir(), func(ctx context.Context, target remote.Target) (Lease, error) {
				if review.CompareAndSwap(true, false) {
					block()
				}
				return s.acquire(ctx, target)
			})
			defer unblock()
			must(t, m.Enqueue([]Request{r, other}))
			target := await(t, m, 0, state(Conflict))
			renaming := await(t, m, 1, state(Conflict))
			review.Store(phase == "review")
			ch, err := m.ReviewUpload(target.ID)
			must(t, err)
			if phase == "commit" {
				must(t, m.Action(target.ID, "overwrite", (<-ch).ReviewID, false))
			}
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("worker did not reach barrier")
			}
			if m.Action(renaming.ID, "rename", "item", false) == nil {
				t.Error("accepted rename over in-flight destination")
			}
			unblock()
			if phase == "review" {
				checked := <-ch
				if m.Action(renaming.ID, "rename", "item", false) == nil {
					t.Error("accepted rename while confirmation open")
				}
				must(t, m.Action(target.ID, "overwrite", checked.ReviewID, false))
			}
			await(t, m, 0, state(Completed))
			checkReplacement(t, c, r.Destination, "payload")
			if s.calls.Load() != 1 || m.Snapshot()[1].Destination != other.Destination {
				t.Fatal("duplicate destination after publication")
			}
		})
	}
}

func TestUploadScannedDestinationCollision(t *testing.T) {
	for _, phase := range []string{"completed", "restart", "verifying", "review", "commit"} {
		t.Run(phase, func(t *testing.T) {
			s, first, c := replacementFixture(t)
			dir := first
			dir.Source, dir.SourceDir, dir.Destination = t.TempDir(), true, "/tree"
			must(t, c.Mkdir(dir.Destination))
			must(t, os.WriteFile(filepath.Join(dir.Source, "child"), []byte("scanned"), 0600))
			prior := first
			prior.Destination = "/tree/child"
			if phase != "completed" && phase != "restart" {
				putReplacement(t, c, prior.Destination, "old")
			}
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			block := func() { close(entered); <-release }
			var reviewing atomic.Bool
			if phase == "commit" {
				s.before = block
			}
			m := pauseUploads(t, func(ctx context.Context, target remote.Target) (Lease, error) {
				if reviewing.CompareAndSwap(true, false) {
					block()
				}
				return s.acquire(ctx, target)
			}, []Request{first, prior, dir}, 2)
			defer unblock()
			seed := await(t, m, 0, state(Conflict))
			parent := m.Snapshot()[2]
			m.SetConcurrency(2, 2)
			var checked Task
			var reviewingDone <-chan Task
			switch phase {
			case "completed", "restart":
				await(t, m, 1, state(Completed))
				if phase == "restart" {
					m.Clear()
					shutdown(t, m)
					m = queue(t, filepath.Dir(m.dir), s.acquire)
					m.Reconnect(first.Target)
				}
				approveReplacement(t, m, seed, true)
				await(t, m, 0, state(Completed))
				m.Clear()
			case "verifying":
				j := await(t, m, 1, state(Conflict))
				reviewing.Store(true)
				var err error
				reviewingDone, err = m.ReviewUpload(j.ID)
				must(t, err)
			case "review":
				checked = reviewReplacement(t, m, await(t, m, 1, state(Conflict)))
			case "commit":
				approveReplacement(t, m, await(t, m, 1, state(Conflict)), false)
			}
			if phase == "verifying" || phase == "commit" {
				select {
				case <-entered:
				case <-time.After(5 * time.Second):
					t.Fatal("worker did not reach barrier")
				}
			}
			idx := len(m.Snapshot())
			must(t, m.Action(parent.ID, "resume", "", false))
			child := await(t, m, idx, func(j Task) bool {
				return j.NameConflict || j.State == Completed || j.State == Conflict || j.State == Failed || phase == "commit"
			})
			if !child.NameConflict || child.CanOverwrite {
				t.Error("scanned duplicate not isolated", child.State)
			}
			unblock()
			if got := await(t, m, idx, state(Conflict)); !got.NameConflict || got.CanOverwrite {
				t.Fatal("duplicate became eligible")
			}
			if phase == "verifying" {
				if got := <-reviewingDone; got.ReviewID != "" || !got.NameConflict || got.State != Conflict {
					t.Fatal("pending review survived a new name collision")
				}
				checkReplacement(t, c, prior.Destination, "old")
			} else if phase == "review" {
				if m.Action(checked.ID, "overwrite", checked.ReviewID, false) == nil {
					t.Fatal("consent survived a new name collision")
				}
				checkReplacement(t, c, prior.Destination, "old")
			} else {
				if phase == "commit" {
					await(t, m, 1, state(Completed))
				}
				if s.calls.Load() != 1 {
					t.Fatal("unexpected automatic replacement", s.calls.Load())
				}
				checkReplacement(t, c, prior.Destination, "payload")
			}
		})
	}
}
