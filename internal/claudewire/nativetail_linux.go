//go:build linux

package claudewire

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// OSTail is the production TailFS: one open(2) without O_NOFOLLOW's final-link following and without blocking, and fstat and pread on the descriptor.
type OSTail struct{}

type osTailFile struct {
	fd   int
	path string
}

// OpenTail opens path read-only. A final symbolic link is refused (claudecode.ErrTailRefused); a FIFO opens without waiting and is refused by the caller's fstat check.
func (OSTail) OpenTail(path string) (claudecode.TailFile, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%w: %s is a symbolic link", claudecode.ErrTailRefused, path)
		}
		return nil, &osTailError{op: "open", path: path, err: err}
	}
	return &osTailFile{fd: fd, path: path}, nil
}

type osTailError struct {
	op, path string
	err      error
}

func (e *osTailError) Error() string {
	return "claudecode: " + e.op + " " + e.path + ": " + e.err.Error()
}
func (e *osTailError) Unwrap() error { return e.err }

func (f *osTailFile) Stat() (claudecode.TailInfo, error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(f.fd, &st); err != nil {
		return claudecode.TailInfo{}, &osTailError{op: "fstat", path: f.path, err: err}
	}
	return claudecode.TailInfo{Size: st.Size, Mode: tailMode(st.Mode), UID: st.Uid, Nlink: uint64(st.Nlink), MTime: time.Unix(int64(st.Mtim.Sec), int64(st.Mtim.Nsec)), Dev: uint64(st.Dev), Ino: st.Ino}, nil
}

func (f *osTailFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := syscall.Pread(f.fd, p, off)
	if err != nil {
		return 0, &osTailError{op: "read", path: f.path, err: err}
	}
	if n == 0 && len(p) > 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (f *osTailFile) Close() error { return syscall.Close(f.fd) }

func tailMode(m uint32) fs.FileMode {
	out := fs.FileMode(m & 0o777)
	switch m & syscall.S_IFMT {
	case syscall.S_IFDIR:
		out |= fs.ModeDir
	case syscall.S_IFLNK:
		out |= fs.ModeSymlink
	case syscall.S_IFREG:
	default:
		out |= fs.ModeIrregular
	}
	return out
}
