package transfer

import (
	"bytes"
	"errors"
	"os"
	"path"
	"strings"
	"testing"
	"time"
)

func TestCancelClean(t *testing.T) {
	for _, scenario := range []string{"owned", "substitution", "tamper", "offline", "alias"} {
		t.Run(scenario, func(t *testing.T) {
			both(t, func(t *testing.T, up bool) {
				m := queue(t, t.TempDir(), fixture)
				req := request(t, up, bytes.Repeat([]byte("item"), 100000))
				m.SetLimit(65536)
				must(t, m.Enqueue([]Request{req}))
				j := await(t, m, 0, func(j Task) bool { return j.CanClean })
				rec := m.snapshotForDisk().Records[0]
				must(t, os.WriteFile(req.Destination, []byte("unrelated"), 0600))
				if m.Action(j.ID, "cancel-clean", "", true) == nil {
					t.Fatal("batch requested removal")
				}
				var aliasData []byte
				switch scenario {
				case "alias":
					must(t, os.Remove(req.Destination))
					must(t, os.Link(rec.Temp, req.Destination))
					var e error
					aliasData, e = os.ReadFile(req.Destination)
					must(t, e)
				case "offline":
					m.Disconnect(j.Target.ID)
					if m.Action(j.ID, "cancel-clean", "", false) == nil {
						t.Fatal("offline discard")
					}
					must(t, m.Action(j.ID, "cancel", "", false))
				case "substitution":
					data, err := os.ReadFile(rec.Temp)
					must(t, err)
					must(t, os.Rename(rec.Temp, rec.Temp+".owned"))
					must(t, os.WriteFile(rec.Temp, data, 0600))
				case "tamper":
					f, err := os.OpenFile(rec.Temp, os.O_WRONLY, 0)
					must(t, err)
					_, err = f.WriteAt([]byte("!"), 0)
					must(t, err)
					must(t, f.Close())
				}
				if scenario != "offline" {
					must(t, m.Action(j.ID, "cancel-clean", "", false))
				}
				for end := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
					m.mu.Lock()
					stopped := m.jobs[0].cancel == nil
					m.mu.Unlock()
					if stopped {
						break
					}
					if time.Now().After(end) {
						t.Fatal("worker did not finish")
					}
				}
				result := m.Snapshot()[0]
				if result.State != Canceled || result.CanClean {
					t.Fatal(result.State, result.Reason)
				}
				if scenario == "alias" {
					checkFile(t, req.Destination, aliasData)
					a, e := os.Stat(rec.Temp)
					must(t, e)
					b, e := os.Stat(req.Destination)
					must(t, e)
					if !os.SameFile(a, b) {
						t.Fatal("alias lost")
					}
					if up {
						data, e := os.ReadFile(req.Destination)
						must(t, e)
						if !bytes.HasSuffix(data, []byte(rec.Nonce)) {
							t.Fatal("modified final marker")
						}
					}
				} else {
					checkFile(t, req.Destination, []byte("unrelated"))
				}
				if scenario == "owned" {
					if result.Reason != errDiscarded.Error() {
						t.Fatal(result.Reason)
					}
					name := rec.Temp
					if up {
						name = path.Dir(name)
					}
					if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
						t.Fatal("stage retained", err)
					}
				} else {
					if !strings.Contains(result.Reason, "retained") {
						t.Fatal(result.Reason)
					}
					if _, err := os.Lstat(rec.Temp); err != nil {
						t.Fatal("unverified partial removed", err)
					}
				}
			})
		})
	}
}

func TestCancelCleanGuards(t *testing.T) {
	for _, j := range []*job{
		{record: record{Committing: true}},
		{record: record{Published: true}},
		{record: record{Sealed: true}},
	} {
		j.ID, j.Temp, j.State, j.Offset = "id", "temp", Running, 1
		j.cancel = func() {}
		m := Manager{jobs: []*job{j}}
		if m.Action(j.ID, "cancel-clean", "", false) == nil || j.discard {
			t.Fatal("unsafe discard")
		}
	}
}

func TestResumedUploadCannotDiscardClonedPair(t *testing.T) {
	dir := t.TempDir()
	m := queue(t, dir, fixture)
	m.SetLimit(64 << 10)
	req := request(t, true, bytes.Repeat([]byte("data"), 100000))
	must(t, m.Enqueue([]Request{req}))
	await(t, m, 0, func(j Task) bool { return j.CanClean })
	shutdown(t, m)
	rec := m.jobs[0].record
	// Recreate the legacy two-name checkpoint, then replace both names.
	rec.RenameStage = false
	rec.Witness = newID()
	witness := path.Join(path.Dir(rec.Temp), rec.Witness)
	must(t, os.Link(rec.Temp, witness))
	legacy := Manager{dir: m.dir, jobs: []*job{{record: rec}}, limit: 64 << 10}
	must(t, legacy.save())
	data, err := os.ReadFile(rec.Temp)
	must(t, err)
	must(t, os.Rename(rec.Temp, rec.Temp+".original"))
	must(t, os.Rename(witness, witness+".original"))
	must(t, os.WriteFile(rec.Temp, data, 0600))
	must(t, os.Link(rec.Temp, witness))
	m = queue(t, dir, fixture)
	m.Reconnect(req.Target)
	resumed := await(t, m, 0, func(j Task) bool { return j.State == Running && j.Offset > rec.Offset })
	if resumed.CanClean || m.Action(resumed.ID, "cancel-clean", "", false) == nil {
		t.Fatal("accepted cleanup of a reopened pair")
	}
	must(t, m.Action(resumed.ID, "cancel", "", false))
	shutdown(t, m)
	for _, name := range []string{rec.Temp, witness} {
		if _, err := os.Lstat(name); err != nil {
			t.Fatal("removed clone", err)
		}
	}
}
