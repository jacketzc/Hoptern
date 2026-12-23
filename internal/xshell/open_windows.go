package xshell

import (
	"os"
	"path/filepath"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

func openSource(name string) (*os.File, error) {
	name, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	f, err := winfile.Open(name, windows.FILE_GENERIC_READ, windows.FILE_OPEN, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) != nil || !validSourceInfo(info) {
		f.Close()
		return nil, os.ErrInvalid
	}
	return f, nil
}

func validSourceInfo(info windows.ByHandleFileInformation) bool {
	return info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 &&
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 || info.NumberOfLinks == 1)
}
