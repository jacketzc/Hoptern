package transfer

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"

	"github.com/jacketzc/Hoptern/internal/remote"
)

func TestRestoreAdmission(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	acq := func(ctx context.Context, t remote.Target) (Lease, error) { calls.Add(1); return fixture(ctx, t) }
	m := queue(t, dir, acq)
	m.SetLimit(128 * 1024)
	data := bytes.Repeat([]byte("data"), 100000)
	a, b := request(t, true, data), request(t, false, data)
	a.Target.CredentialRef = "version-one"
	b.Target = a.Target
	must(t, m.Enqueue([]Request{a, b}))
	first := await(t, m, 0, mid)
	second := await(t, m, 1, mid)
	must(t, m.Action(first.ID, "pause", "", false))
	shutdown(t, m)
	m = queue(t, dir, acq)
	m.RestoreTargets(map[string]remote.Target{a.Target.ID: a.Target})
	m.SetLimit(0)
	m.Reconnect(a.Target)
	other := a.Target
	other.CredentialRef = "version-two"
	if m.Authorize(second.ID, other) {
		t.Fatal("bound different credentials")
	}
	other = a.Target
	other.ID = "other"
	if m.Authorize(second.ID, other) {
		t.Fatal("bound different ID")
	}
	j := m.Snapshot()
	if j[0].State != Paused || j[1].State != Paused || calls.Load() != 2 {
		t.Fatal("unrequested restart")
	}
	if !m.Authorize(second.ID, b.Target) {
		t.Fatal("original profile did not rebind")
	}
	must(t, m.Action(second.ID, "resume", "", false))
	await(t, m, 1, state(Completed))
	if calls.Load() != 3 || m.Snapshot()[0].State != Paused {
		t.Fatal("manual pause changed")
	}
	checkFile(t, b.Destination, data)
}
