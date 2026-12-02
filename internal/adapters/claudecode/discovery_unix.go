//go:build unix

package claudecode

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// OSTree is the production TreeFS: lstat (no symlink followed) and directory names read through an O_NOFOLLOW|O_DIRECTORY
// descriptor. It cannot open a file.
type OSTree struct{}

func nodeKind(m uint32) fs.FileMode {
	switch m & syscall.S_IFMT {
	case syscall.S_IFDIR:
		return fs.ModeDir
	case syscall.S_IFLNK:
		return fs.ModeSymlink
	case syscall.S_IFREG:
		return 0
	case syscall.S_IFIFO:
		return fs.ModeNamedPipe
	case syscall.S_IFSOCK:
		return fs.ModeSocket
	case syscall.S_IFCHR:
		return fs.ModeDevice | fs.ModeCharDevice
	default:
		return fs.ModeDevice
	}
}

// Lstat reports type and identity without following a symlink.
func (OSTree) Lstat(p string) (NodeInfo, error) {
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return NodeInfo{}, &fs.PathError{Op: "lstat", Path: p, Err: err}
	}
	return NodeInfo{Mode: nodeKind(uint32(st.Mode)) | fs.FileMode(st.Mode&0o777), Dev: uint64(st.Dev), Ino: uint64(st.Ino), MTime: statMTime(&st)}, nil
}

type osDir struct{ f *os.File }

func (d osDir) Next(n int) ([]string, bool, error) {
	names, err := d.f.Readdirnames(n)
	if errors.Is(err, io.EOF) {
		return names, true, nil
	}
	return names, false, err
}
func (d osDir) Close() error { return d.f.Close() }

// OpenDir opens a directory for reading names; a symlink in the last component is refused (O_NOFOLLOW).
func (OSTree) OpenDir(p string) (DirReader, error) {
	fd, err := syscall.Open(p, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: p, Err: err}
	}
	return osDir{f: os.NewFile(uintptr(fd), "dir")}, nil
}
