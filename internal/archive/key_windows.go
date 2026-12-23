package archive

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

func openKey(path string) (*os.File, error) {
	// Exclude UNC and device namespaces, mapped shares and alternate streams.
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || strings.Contains(path[2:], ":") {
		return nil, errKey
	}
	root, err := windows.UTF16PtrFromString(volume + "\\")
	if err != nil || windows.GetDriveType(root) == windows.DRIVE_REMOTE {
		return nil, errKey
	}
	return winfile.Open(path, windows.FILE_GENERIC_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
}

func singleLink(f *os.File, _ os.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil && unlinkedKey(info)
}

func unlinkedKey(info windows.ByHandleFileInformation) bool {
	return info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 && info.NumberOfLinks == 1
}
