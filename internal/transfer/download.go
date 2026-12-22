package transfer

import (
	"os"
	"strings"
)

// A native file drag exposes an actual path outside Hoptern. Bind it to
// the local object that the worker just published. Never serialize this
// capability or infer it from historical paths in the queue manifest.
type downloadStamp struct {
	name     string
	size     int64
	owner    objectID
	change   int64
	modified int64
}

func inspectDownload(name string) (downloadStamp, bool) {
	if !Paths(false).valid(name) || strings.HasPrefix(name, `\\`) {
		return downloadStamp{}, false
	}
	// Reuse the non-following open on both platforms. No payload reads,
	// network transfer or background download from a native drag callback.
	f, err := openLocal(name, os.O_RDONLY)
	if err != nil {
		return downloadStamp{}, false
	}
	info, err := f.Stat()
	if f.Close() != nil || err != nil {
		return downloadStamp{}, false
	}
	id, err := identity(info)
	if err != nil {
		return downloadStamp{}, false
	}
	var version destinationVersion
	localVersion(info, &version)
	if version.ChangeNS == 0 {
		return downloadStamp{}, false
	}
	return downloadStamp{name, info.Size(), id, version.ChangeNS, info.ModTime().UnixNano()}, true
}

func (r *record) rememberDownload() {
	r.download = nil
	if r.Upload || r.Directory || r.SourceDir || r.Temp == "" || r.Offset != r.Size {
		return
	}
	if stamp, ok := inspectDownload(r.Destination); ok && stamp.owner == r.Owner && stamp.size == r.Size {
		r.download = &stamp
	}
}

// CanDragDownload is cheap enough for row layout.
func (t Task) CanDragDownload() bool {
	return t.download != nil && t.State == Completed && !t.Upload && !t.Directory && !t.SourceDir &&
		t.Destination == t.download.name && t.Size == t.download.size && t.Offset == t.Size
}

// DragDownload returns a path only at drag start, after rechecking that
// the download has not been replaced, moved, edited or linked elsewhere.
func (t Task) DragDownload() (string, bool) {
	if t.CanDragDownload() {
		if now, ok := inspectDownload(t.Destination); ok && now == *t.download {
			return t.Destination, true
		}
	}
	return "", false
}
