package managedkeys

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

// storage.Write uses write-through replacement on Windows.
func SyncDir(string) error { return nil }

func localName(path string) string {
	name, _ := localPath(path)
	return name
}

func localPath(path string) (string, error) {
	path = filepath.FromSlash(path)
	for _, prefix := range []string{`\\?\`, `\\.\`, `\??\`} {
		if rest, ok := strings.CutPrefix(path, prefix); ok && len(rest) >= 3 && rest[1:3] == `:\` {
			path = rest
			break
		}
	}
	// Win32 cleans directory components such as "keys." before opening
	// the file. Use its lexical rules before the literal NT-relative open.
	if len(path) >= 3 && path[1:3] == `:\` && (strings.Contains(path, `.\`) || strings.Contains(path, ` \`)) {
		return windows.FullPath(path)
	}
	return strings.TrimRight(filepath.Clean(path), " ."), nil
}

// Never follow a reparse point or contact a remote share to decide whether
// deletion is safe. An unsupported name or failed identity query defers it.
func (r Record) Alias(root, path string) (bool, error) {
	path, err := localPath(path)
	if err != nil {
		return false, err
	}
	if !filepath.IsAbs(path) {
		return false, nil
	}
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' {
		return false, os.ErrInvalid
	}
	if !strings.EqualFold(volume, filepath.VolumeName(root)) {
		drive, err := windows.UTF16PtrFromString(volume + `\`)
		if err != nil || windows.GetDriveType(drive) != windows.DRIVE_FIXED {
			return false, os.ErrInvalid
		}
	}
	f, err := winfile.Open(path, windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return false, err
	}
	id, err := fileID(info)
	return id == r.Identity, err
}

func ensureDirectory(root string) error {
	parent, err := winfile.Open(root, windows.FILE_TRAVERSE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return err
	}
	defer parent.Close()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	dir, err := openRelative(parent, "keys", sd, windows.FILE_TRAVERSE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN_IF, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return err
	}
	return dir.Close()
}

func openRelative(parent *os.File, base string, sd *windows.SECURITY_DESCRIPTOR, access, share, disposition, options uint32) (*os.File, error) {
	name, err := windows.NewNTUnicodeString(base)
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE, SecurityDescriptor: sd}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var status windows.IO_STATUS_BLOCK
	var h windows.Handle
	if err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, &oa, &status, nil, 0, share, disposition, options|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), filepath.Join(parent.Name(), base)), nil
}

// Keep both the checked parent and the file open without delete sharing
// through the profile rename. Deny concurrent writes to the key as well.
func pin(path string) (*os.File, func(), error) {
	root, err := winfile.Open(filepath.Dir(filepath.Dir(path)), windows.FILE_TRAVERSE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	dir, err := openRelative(root, "keys", nil, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return nil, nil, err
	}
	if err = private(dir); err != nil {
		dir.Close()
		return nil, nil, err
	}
	f, err := openRelative(dir, filepath.Base(path), nil, windows.GENERIC_READ, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		dir.Close()
		return nil, nil, err
	}
	return f, func() { f.Close(); dir.Close() }, nil
}

func private(f *os.File) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return os.ErrPermission
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		return os.ErrPermission
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err = windows.GetAce(acl, 0, &ace); err != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user.User.Sid) {
		return os.ErrPermission
	}
	return nil
}

func openKey(path string, create, remove bool) (*os.File, error) {
	dir, err := winfile.Open(filepath.Dir(path), windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if err = private(dir); err != nil {
		return nil, err
	}
	access, mode := uint32(windows.GENERIC_READ), uint32(windows.FILE_OPEN)
	if create {
		// winfile.Open installs a protected current-user DACL at FILE_CREATE.
		access |= windows.GENERIC_WRITE
		mode = windows.FILE_CREATE
	}
	if remove {
		access |= windows.DELETE
	}
	return winfile.Open(path, access, mode, windows.FILE_NON_DIRECTORY_FILE)
}

func identity(f *os.File) (string, error) {
	if err := private(f); err != nil {
		return "", err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return "", err
	}
	return managedFileID(info)
}

// Only a managed object must be private to one name. External profiles
// can point to any hard link, including another name for a managed file.
func managedFileID(info windows.ByHandleFileInformation) (string, error) {
	if info.NumberOfLinks != 1 {
		return "", os.ErrPermission
	}
	return fileID(info)
}

func fileID(info windows.ByHandleFileInformation) (string, error) {
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileIndexLow|info.FileIndexHigh == 0 {
		return "", os.ErrPermission
	}
	return fmt.Sprintf("%x-%x-%x-%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.Nanoseconds()), nil
}

func unlink(f *os.File) error {
	remove := byte(1)
	return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &remove, 1)
}
