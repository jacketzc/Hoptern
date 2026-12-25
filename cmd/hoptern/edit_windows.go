package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"unsafe"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

// Editors often save via a sibling and rename. Protect the directory and
// inherit its current-user-only ACL on those replacements and snapshots.
func privateEditDir(dir string) error {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + owner.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(name, &sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	// The protected ACL is installed atomically by CreateDirectory. Inspect
	// the checked handle on both creation and restart. Resetting an inheritable
	// DACL would also request propagation into every live editor file.
	f, err := winfile.Open(dir, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return fmt.Errorf("open private edit directory: %w", err)
	}
	defer f.Close()
	actual, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read edit directory permissions: %w", err)
	}
	control, _, err := actual.Control()
	if err != nil {
		return err
	}
	acl, _, err := actual.DACL()
	if err != nil {
		return err
	}
	var grant *windows.ACCESS_ALLOWED_ACE
	const inherit = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	if control&windows.SE_DACL_PROTECTED == 0 || acl == nil || acl.AceCount != 1 ||
		windows.GetAce(acl, 0, &grant) != nil || grant.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
		grant.Header.AceFlags != inherit || !owner.User.Sid.Equals((*windows.SID)(unsafe.Pointer(&grant.SidStart))) {
		return errors.New("edit directory requires a protected current-user-only ACL")
	}
	return nil
}

// Use the system text editor by absolute path, never the file's shell verb.
func systemTextEditor(name string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	return runTextEditor(filepath.Join(system, "notepad.exe"), name)
}
