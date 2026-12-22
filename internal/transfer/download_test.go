package transfer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDownloadDragIdentity(t *testing.T) {
	m := queue(t, t.TempDir(), fixture)
	data := []byte("payload")
	req := request(t, false, data)
	req.Destination = filepath.Join(filepath.Dir(req.Destination), "space # % 中文.txt")
	must(t, m.Enqueue([]Request{req}))
	task := await(t, m, 0, state(Completed))
	name, ok := task.DragDownload()
	if !ok || name != req.Destination {
		t.Fatal("download not available")
	}
	reject := func(task Task) {
		t.Helper()
		if name, ok := task.DragDownload(); ok || name != "" {
			t.Fatal("offered unsafe file")
		}
	}
	for _, state := range []string{Running, Verifying, Failed, Canceled} {
		other := task
		other.State = state
		reject(other)
	}
	for _, mutate := range []func(*Task){
		func(v *Task) { v.Upload = true },
		func(v *Task) { v.Directory = true },
		func(v *Task) { v.Destination = req.Source },
		func(v *Task) { v.Offset-- },
	} {
		other := task
		mutate(&other)
		reject(other)
	}
	b, err := json.Marshal(task)
	must(t, err)
	var restored Task
	must(t, json.Unmarshal(b, &restored))
	reject(restored)
	info, err := os.Stat(name)
	must(t, err)
	must(t, os.Rename(name, name+".moved"))
	reject(task)
	must(t, os.WriteFile(name, data, 0600))
	must(t, os.Chtimes(name, info.ModTime(), info.ModTime()))
	reject(task)
	must(t, os.Remove(name))
	if err := os.Symlink(name+".moved", name); err == nil {
		reject(task)
	} else if os.PathSeparator == '/' {
		t.Fatal(err)
	}
}
