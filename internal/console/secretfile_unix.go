//go:build unix

package console

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/security"
	"golang.org/x/sys/unix"
)

func ownerUID(info fs.FileInfo) (uint32, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint32(st.Uid), true
}

func readGateSecret(path string, serviceUID uint32, parse func([]byte) ([]byte, error)) ([]byte, error) {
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
	return parse(b)
}

// checkAncestors applies the every-ancestor rule from the root down to dir with the shared private path chain of ADR-032 S1
// (security.CheckPrivateChain), so the gate, config check and doctor cannot drift: each component must be a directory owned by
// root or the service user and not group- or other-writable, unless it is sticky and root-owned. The messages stay the gate's own.
func checkAncestors(dir string, serviceUID uint32, stat func(string) (fs.FileInfo, error)) error {
	issues, exists, err := security.CheckPrivateChain(dir, int(serviceUID), security.ChainOptions{Lstat: stat,
		Owner: func(_ string, info fs.FileInfo) (uint32, bool) { return ownerUID(info) }})
	if err != nil || !exists {
		return errors.New("gate secret file: an ancestor directory cannot be inspected")
	}
	if len(issues) == 0 {
		return nil
	}
	switch issues[0].Kind {
	case security.ChainNotDir:
		return errors.New("gate secret file: an ancestor is not a directory")
	case security.ChainSymlink:
		return errors.New("gate secret file: an ancestor is a symbolic link")
	case security.ChainNotOwned:
		return errors.New("gate secret file: an ancestor directory is owned by neither root nor the service user")
	case security.ChainWritable:
		return errors.New("gate secret file: an ancestor directory is group- or other-writable")
	default:
		return errors.New("gate secret file: an ancestor directory cannot be inspected")
	}
}
