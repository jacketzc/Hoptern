package update

import (
	"os"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

func stagePackage(dir *os.File, name string) (*os.File, error) {
	return winfile.CreateExclusiveAt(dir, name+".part")
}

func publishPackage(f, _ *os.File, name string) error {
	return winfile.PublishSibling(f, name)
}

func discardPackage(f *os.File) error {
	remove := byte(1)
	return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &remove, 1)
}
