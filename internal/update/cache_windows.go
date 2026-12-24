package update

import (
	"fmt"
	"os"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

func openCacheObject(path string, directory, remove bool) (*os.File, error) {
	access, options := uint32(windows.FILE_GENERIC_READ), uint32(windows.FILE_NON_DIRECTORY_FILE)
	if directory {
		options = windows.FILE_DIRECTORY_FILE
	}
	if remove {
		access |= windows.DELETE
	}
	return winfile.Open(path, access, windows.FILE_OPEN, options)
}

func cacheIdentity(f *os.File) string {
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) != nil ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		info.FileIndexHigh|info.FileIndexLow == 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 && info.NumberOfLinks != 1 {
		return ""
	}
	return fmt.Sprintf("%x-%x-%x-%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.Nanoseconds())
}

func unlinkCacheObject(f *os.File, _ bool) error {
	return discardPackage(f)
}
