package claudecode

import (
	"errors"
	"io/fs"
	"syscall"
	"time"
)

// OSFS is the production FS.
type OSFS struct{}

// Lstat reports mode, owner and link count without following symlinks.
func (OSFS) Lstat(p string) (FileInfo, error) {
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return FileInfo{}, &fs.PathError{Op: "lstat", Path: p, Err: err}
	}
	return FileInfo{Mode: modeFromStat(st.Mode), UID: st.Uid, Nlink: uint64(st.Nlink), MTime: time.Unix(int64(st.Mtim.Sec), int64(st.Mtim.Nsec))}, nil
}

// Readlink reports the target of a symbolic link (the sandbox tool check follows a root-owned link chain; nothing else reads links).
func (OSFS) Readlink(p string) (string, error) {
	buf := make([]byte, 4096)
	n, err := syscall.Readlink(p, buf)
	if err != nil {
		return "", &fs.PathError{Op: "readlink", Path: p, Err: err}
	}
	if n >= len(buf) {
		return "", &fs.PathError{Op: "readlink", Path: p, Err: errors.New("link target too long")}
	}
	return string(buf[:n]), nil
}

func modeFromStat(m uint32) fs.FileMode {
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
	if m&syscall.S_ISUID != 0 {
		out |= fs.ModeSetuid
	}
	if m&syscall.S_ISGID != 0 {
		out |= fs.ModeSetgid
	}
	if m&syscall.S_ISVTX != 0 {
		out |= fs.ModeSticky
	}
	return out
}
