package profile

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockProfile(name string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	// No sharing. Opening the reparse point itself also rejects dangling links
	// without creating their targets. Closing the process handle releases the lock.
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var st windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &st); err != nil || st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || st.NumberOfLinks != 1 {
		windows.CloseHandle(h)
		if err == nil {
			err = Invalid
		}
		return nil, err
	}
	return os.NewFile(uintptr(h), name), nil
}
