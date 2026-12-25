package update

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// With no directory entry there is no partial pathname to exchange or clean
// up. Fail closed if this cache filesystem lacks anonymous temporary files.
func stagePackage(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func publishPackage(f, dir *os.File, name string) error {
	// The proc descriptor permits unprivileged linkat for O_TMPFILE. The
	// kernel creates the name only if vacant, in the original directory.
	source := "/proc/self/fd/" + strconv.Itoa(int(f.Fd()))
	return unix.Linkat(unix.AT_FDCWD, source, int(dir.Fd()), name, unix.AT_SYMLINK_FOLLOW)
}

func discardPackage(*os.File) error {
	// Closing the last descriptor releases the unpublished inode.
	return nil
}
