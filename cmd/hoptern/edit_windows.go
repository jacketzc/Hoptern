package main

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

var assocQueryString = windows.NewLazySystemDLL("shlwapi.dll").NewProc("AssocQueryStringW")

// Query only the executable for the user's plain-text Open verb. Never
// interpret a registry command line or invoke the target file's association.
func associatedExecutable(ext string) (string, error) {
	const (
		assocfNoTruncate   = 0x20
		assocfVerify       = 0x40
		assocfNoFixups     = 0x100
		assocstrExecutable = 2
	)
	if err := assocQueryString.Find(); err != nil {
		return "", err
	}
	extension, err := windows.UTF16PtrFromString(ext)
	if err != nil {
		return "", err
	}
	open, _ := windows.UTF16PtrFromString("open")
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	hr, _, _ := assocQueryString.Call(assocfNoTruncate|assocfVerify|assocfNoFixups, assocstrExecutable,
		uintptr(unsafe.Pointer(extension)), uintptr(unsafe.Pointer(open)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if hr != 0 || n < 2 || n > uint32(len(buf)) || buf[n-1] != 0 {
		return "", os.ErrNotExist
	}
	return windows.UTF16ToString(buf[:n]), nil
}

func defaultTextEditor(query func(string) (string, error)) (string, error) {
	exe, err := query(".txt")
	if err != nil {
		return "", err
	}
	if !validEditor(exe) || len(filepath.VolumeName(exe)) != 2 || !filepath.IsLocal(exe[3:]) {
		return "", os.ErrInvalid
	}
	// The association can name a script host, shell or broker. Accept only
	// recognized editors that take a single document path directly.
	switch strings.ToLower(filepath.Base(exe)) {
	case "notepad.exe", "notepad++.exe", "notepad2.exe", "notepad3.exe",
		"code.exe", "code - insiders.exe", "vscodium.exe", "codium.exe",
		"sublime_text.exe", "gvim.exe", "emacs.exe", "kate.exe":
		return exe, nil
	}
	return "", os.ErrInvalid
}

func systemTextEditor(name string) error {
	exe, err := defaultTextEditor(associatedExecutable)
	if err != nil {
		return err
	}
	return runTextEditor(exe, name)
}
