// Package sftptest presents temporary Windows files as a POSIX SFTP server.
// The runner keeps TEMP on the checkout drive. Only test code imports this.
package sftptest

import (
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/pkg/sftp"
	"golang.org/x/sys/windows"
)

func OpenSSHServer() string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "OpenSSH", "sftp-server.exe")
}

func Path(name string) string {
	return filepath.ToSlash(name[len(filepath.VolumeName(name)):])
}

// NTFS has no Unix mode bits. Model the server's private umask and chmod
// here, without weakening the client's staging or ownership checks.
type server struct{ modes sync.Map }

func New(conn io.ReadWriteCloser, dir string) (*sftp.RequestServer, error) {
	s := new(server)
	return sftp.NewRequestServer(conn, sftp.Handlers{FileGet: s, FilePut: s, FileCmd: s, FileList: s}, sftp.WithStartDirectory(Path(dir))), nil
}

func (s *server) Fileread(r *sftp.Request) (io.ReaderAt, error)  { return s.OpenFile(r) }
func (s *server) Filewrite(r *sftp.Request) (io.WriterAt, error) { return s.OpenFile(r) }
func (s *server) OpenFile(r *sftp.Request) (sftp.WriterAtReaderAt, error) {
	path, err := windows.UTF16PtrFromString(filepath.FromSlash(r.Filepath))
	if err != nil {
		return nil, err
	}
	flags := r.Pflags()
	access, mode := uint32(windows.GENERIC_READ), uint32(windows.OPEN_EXISTING)
	if flags.Write {
		access |= windows.GENERIC_WRITE
	}
	switch {
	case flags.Creat && flags.Excl:
		mode = windows.CREATE_NEW
	case flags.Creat && flags.Trunc:
		mode = windows.CREATE_ALWAYS
	case flags.Creat:
		mode = windows.OPEN_ALWAYS
	case flags.Trunc:
		mode = windows.TRUNCATE_EXISTING
	}
	h, err := windows.CreateFile(path, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, mode, 0, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), r.Filepath), nil
}

func (s *server) Filecmd(r *sftp.Request) error {
	name := r.Filepath
	switch r.Method {
	case "Setstat":
		flags, a := r.AttrFlags(), r.Attributes()
		if flags.Permissions {
			s.modes.Store(name, a.FileMode().Perm())
		}
		if flags.Size {
			return os.Truncate(name, int64(a.Size))
		}
		if flags.Acmodtime {
			return os.Chtimes(name, a.AccessTime(), a.ModTime())
		}
		return nil
	case "Mkdir":
		return os.Mkdir(name, 0700)
	case "Link", "Rename":
		if _, err := os.Lstat(r.Target); err == nil {
			return os.ErrExist
		}
		op := os.Link
		if r.Method == "Rename" {
			op = os.Rename
		}
		if err := op(name, r.Target); err != nil {
			return err
		}
		if mode, ok := s.modes.Load(name); ok {
			s.modes.Store(r.Target, mode)
			if r.Method == "Rename" {
				s.modes.Delete(name)
			}
		}
		return nil
	case "Remove", "Rmdir":
		return os.Remove(name)
	}
	return sftp.ErrSSHFxOpUnsupported
}

func (s *server) PosixRename(r *sftp.Request) error {
	if err := os.Rename(r.Filepath, r.Target); err != nil {
		return err
	}
	s.modes.Delete(r.Target)
	if mode, ok := s.modes.LoadAndDelete(r.Filepath); ok {
		s.modes.Store(r.Target, mode)
	}
	return nil
}

type listing []os.FileInfo

func (l listing) ListAt(out []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(out, l[offset:])
	if n < len(out) {
		return n, io.EOF
	}
	return n, nil
}

type info struct {
	os.FileInfo
	mode os.FileMode
}

func (i info) Mode() os.FileMode { return i.FileInfo.Mode().Type() | i.mode }
func (s *server) stat(name string, st os.FileInfo) os.FileInfo {
	mode := os.FileMode(0600)
	if st.IsDir() {
		mode = 0700
	}
	if v, ok := s.modes.Load(name); ok {
		mode = v.(os.FileMode)
	}
	return info{st, mode}
}
func (s *server) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	name := r.Filepath
	if r.Method == "List" {
		d, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		defer d.Close()
		entries, err := d.Readdir(-1)
		for n, e := range entries {
			entries[n] = s.stat(name+"/"+e.Name(), e)
		}
		return listing(entries), err
	}
	st, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	return listing{s.stat(name, st)}, nil
}
func (s *server) Readlink(name string) (string, error) { return os.Readlink(name) }
