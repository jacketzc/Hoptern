package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

const connectionReset = windows.WSAECONNRESET

type localFile struct{ *os.File }
type localInfo struct {
	os.FileInfo
	id     objectID
	links  uint32
	change int64
}

func (f localFile) Stat() (os.FileInfo, error) {
	st, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	h := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, err
	}
	var basic struct {
		Creation, Access, Write, Change int64
		Attributes                      uint32
	}
	if err = windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return nil, err
	}
	id := objectID{Device: uint64(info.VolumeSerialNumber), Inode: uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)}
	if id.Inode == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, errStage
	}
	return localInfo{st, id, info.NumberOfLinks, basic.Change}, nil
}

// Reject an existing case alias even for directories. Merging two
// distinct POSIX trees into one Windows directory would lose their identity.
func destinationBase(name string) string {
	base := filepath.Base(name)
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return base
	}
	var entry windows.Win32finddata
	h, err := windows.FindFirstFile(p, &entry)
	if err != nil {
		return base
	}
	windows.FindClose(h)
	return windows.UTF16ToString(entry.FileName[:])
}

func statLocal(name string) (os.FileInfo, error) {
	f, err := winfile.Open(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return localFile{f}.Stat()
}

func localVersion(info os.FileInfo, v *destinationVersion) {
	if st, ok := info.(localInfo); ok {
		v.Device, v.Inode, v.ChangeNS = st.id.Device, st.id.Inode, st.change
	}
}

func sameLocal(a, b os.FileInfo) bool {
	x, ok := a.(localInfo)
	y, other := b.(localInfo)
	return ok && other && x.id == y.id && x.change == y.change
}

func localIdentity(info os.FileInfo) (objectID, bool) {
	st, ok := info.(localInfo)
	return st.id, ok && st.links == 1
}

func openLocal(name string, flags int) (file, error) {
	access, create := uint32(windows.FILE_GENERIC_READ), uint32(windows.FILE_OPEN)
	if flags&os.O_RDWR != 0 {
		access |= windows.FILE_GENERIC_WRITE
	}
	if flags&os.O_CREATE != 0 {
		create = windows.FILE_CREATE
	}
	f, err := winfile.Open(name, access, create, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	return localFile{f}, nil
}

func openLocalDir(name string) (file, error) {
	return winfile.Open(name, windows.FILE_GENERIC_READ, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
}

func mkdirLocal(name string) error {
	d, err := winfile.Open(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return err
	}
	return d.Close()
}

func pinnedPartial(r *record) (*os.File, localInfo, error) {
	if filepath.Dir(r.Temp) != filepath.Dir(r.Destination) {
		return nil, localInfo{}, errStage
	}
	f, err := winfile.Open(r.Temp, windows.FILE_GENERIC_READ|windows.DELETE, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return nil, localInfo{}, err
	}
	st, err := localFile{f}.Stat()
	if err == nil {
		err = r.owns(st)
	}
	if err != nil {
		f.Close()
		return nil, localInfo{}, err
	}
	return f, st.(localInfo), nil
}

func (fs filesystem) commitLocal(ctx context.Context, r *record) error {
	f, before, err := pinnedPartial(r)
	if err != nil {
		return err
	}
	defer f.Close()
	if before.Size() != r.Size {
		return errStage
	}
	if r.Replace {
		if _, err = prefix(ctx, f, r.Size, r.Digest); err != nil {
			return err
		}
		// Reject a mutation during the digest before starting another
		// potentially long scan of the approved destination.
		st, e := localFile{f}.Stat()
		if e != nil || !sameLocal(before, st) || st.Size() != r.Size {
			return errors.New("partial changed during final verification")
		}
		if err = fs.conflict(ctx, r); err != nil {
			r.Committing = false
			return err
		}
	}
	now, err := localFile{f}.Stat()
	if err != nil || !sameLocal(before, now) || now.Size() != r.Size || r.owns(now) != nil {
		return errStage
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	err = winfile.Rename(f, r.Destination, r.Replace)
	if errors.Is(err, os.ErrExist) {
		r.Committing = false
		if e := fs.conflict(ctx, r); e != nil {
			return e
		}
	}
	return err
}

func (fs filesystem) discardLocal(ctx context.Context, r *record, before os.FileInfo) error {
	f, now, err := pinnedPartial(r)
	if err != nil {
		return err
	}
	defer f.Close()
	if !sameLocal(before, now) || now.Size() != r.Offset || before.Size() != r.Offset {
		return errStage
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Mark this exact handle for deletion when the live writer closes.
	remove := byte(1)
	return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &remove, 1)
}
