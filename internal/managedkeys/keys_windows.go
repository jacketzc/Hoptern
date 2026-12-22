package managedkeys

import (
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

// storage.Write uses write-through replacement on Windows.
func SyncDir(string) error { return nil }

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
	name, err := windows.NewNTUnicodeString("keys")
	if err != nil {
		return err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE, SecurityDescriptor: sd}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var status windows.IO_STATUS_BLOCK
	var h windows.Handle
	if err = windows.NtCreateFile(&h, windows.FILE_TRAVERSE|windows.SYNCHRONIZE, &oa, &status, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN_IF, windows.FILE_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0); err != nil {
		return err
	}
	return windows.CloseHandle(h)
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
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.NumberOfLinks != 1 || info.FileIndexLow|info.FileIndexHigh == 0 {
		return "", os.ErrPermission
	}
	return fmt.Sprintf("%x-%x-%x-%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.Nanoseconds()), nil
}

func unlink(f *os.File) error {
	remove := byte(1)
	return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &remove, 1)
}
