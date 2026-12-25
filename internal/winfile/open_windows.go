// Package winfile opens disk entries without following reparse points.
package winfile

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

// Open relative to a drive or UNC share so OBJ_DONT_REPARSE applies to all
// user components, but not to the DOS drive mapping itself.
func Open(name string, access, disposition, options uint32) (*os.File, error) {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name || strings.HasPrefix(name, `\\?\`) || strings.HasPrefix(name, `\\.\`) {
		return nil, os.ErrInvalid
	}
	volume := filepath.VolumeName(name)
	relative := strings.TrimPrefix(name[len(volume):], `\`)
	if relative != "" && !filepath.IsLocal(relative) {
		return nil, os.ErrInvalid
	}
	root, err := windows.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return nil, err
	}
	rights := uint32(windows.FILE_READ_ATTRIBUTES)
	if relative == "" {
		if disposition != windows.FILE_OPEN || options&windows.FILE_NON_DIRECTORY_FILE != 0 {
			return nil, os.ErrInvalid
		}
		rights = access
	}
	h, err := windows.CreateFile(root, rights, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	if relative == "" {
		return os.NewFile(uintptr(h), name), nil
	}
	defer windows.CloseHandle(h)
	return openRelative(h, relative, name, access, disposition, options, share)
}

// CreateExclusiveAt creates a private partial under an already opened directory.
// Keep writers and renames excluded until publication or disposal by handle.
func CreateExclusiveAt(parent *os.File, base string) (*os.File, error) {
	if !filepath.IsLocal(base) || filepath.Base(base) != base || base == "." {
		return nil, os.ErrInvalid
	}
	return openRelative(windows.Handle(parent.Fd()), base, filepath.Join(parent.Name(), base),
		windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.DELETE, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE, 0)
}

func openRelative(h windows.Handle, relative, name string, access, disposition, options, sharing uint32) (*os.File, error) {
	n, err := windows.NewNTUnicodeString(relative)
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: h, ObjectName: n, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	if disposition == windows.FILE_CREATE && options&windows.FILE_NON_DIRECTORY_FILE != 0 {
		// Download partials must stay private even inside shared folders.
		owner, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return nil, err
		}
		oa.SecurityDescriptor, err = windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + owner.User.Sid.String() + ")")
		if err != nil {
			return nil, err
		}
	}
	var status windows.IO_STATUS_BLOCK
	var f windows.Handle
	err = windows.NtCreateFile(&f, access|windows.SYNCHRONIZE, &oa, &status, nil, 0, sharing, disposition, options|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err.(windows.NTStatus).Errno()}
	}
	return os.NewFile(uintptr(f), name), nil
}

// Rename publishes the open object. The kernel resolves the final component
// relative to a checked directory and implements no-replace in one operation.
func Rename(f *os.File, to string, replace bool) error {
	parent, err := Open(filepath.Dir(to), windows.FILE_TRAVERSE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return err
	}
	defer parent.Close()
	return renameAt(f, parent, to, replace)
}

// PublishSibling renames an exclusive partial within its own directory.
// A bare component and null RootDirectory select the open file's parent,
// without resolving a destination path or replacing an existing file.
func PublishSibling(f *os.File, base string) error {
	if !filepath.IsLocal(base) || filepath.Base(base) != base || base == "." {
		return os.ErrInvalid
	}
	return renameAt(f, nil, base, false)
}

func renameAt(f, parent *os.File, to string, replace bool) error {
	name, err := windows.UTF16FromString(filepath.Base(to))
	if err != nil {
		return err
	}
	type renameInfo struct {
		replace uint32
		dir     windows.Handle
		length  uint32
		name    [1]uint16
	}
	buf := make([]byte, int(unsafe.Sizeof(renameInfo{}))+2*len(name))
	info := (*renameInfo)(unsafe.Pointer(&buf[0]))
	if replace {
		info.replace = 1
	}
	if parent != nil {
		info.dir = windows.Handle(parent.Fd())
	}
	info.length = uint32(2 * (len(name) - 1))
	copy(unsafe.Slice(&info.name[0], len(name)), name)
	var status windows.IO_STATUS_BLOCK
	if err := windows.NtSetInformationFile(windows.Handle(f.Fd()), &status, &buf[0], uint32(len(buf)), windows.FileRenameInformation); err != nil {
		return &os.LinkError{Op: "rename", Old: f.Name(), New: to, Err: err.(windows.NTStatus).Errno()}
	}
	return nil
}
