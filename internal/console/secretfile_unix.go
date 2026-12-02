//go:build unix

package console

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func ownerUID(info fs.FileInfo) (uint32, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint32(st.Uid), true
}

func readGateSecret(path string, serviceUID uint32) ([]byte, error) {
	dir, base := filepath.Split(path)
	realDir, err := filepath.EvalSymlinks(filepath.Clean(dir))
	if err != nil {
		return nil, errors.New("gate secret file: the directory is inaccessible")
	}
	if err := checkAncestors(realDir, serviceUID, os.Lstat); err != nil {
		return nil, err
	}
	// O_NOFOLLOW rejects a symlink as the last component; O_NONBLOCK keeps a FIFO from blocking the open.
	fd, err := unix.Open(filepath.Join(realDir, base), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("gate secret file: inaccessible (a symlink is refused)")
	}
	f := os.NewFile(uintptr(fd), "gate-secret")
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, errors.New("gate secret file: inaccessible")
	}
	if !info.Mode().IsRegular() || info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 || info.Mode().Perm() != 0o600 {
		return nil, errors.New("gate secret file: must be a regular file with mode 0600")
	}
	if owner, ok := ownerUID(info); !ok || owner != serviceUID {
		return nil, errors.New("gate secret file: must be owned by the service user")
	}
	if info.Size() < 1 || info.Size() > maxSecretFile {
		return nil, errors.New("gate secret file: size out of range")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSecretFile+1))
	if err != nil || len(b) < 1 || len(b) > maxSecretFile {
		return nil, errors.New("gate secret file: unreadable or size out of range")
	}
	return parseSecret(b)
}
