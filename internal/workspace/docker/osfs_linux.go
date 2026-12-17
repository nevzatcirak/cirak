//go:build linux

package docker

import (
	"bufio"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// OSFS is the production file system of the checks. Lstat never follows a link; the owner is read from the inode.
type osFS struct{}

func OSFS() FS { return osFS{} }

func (osFS) Lstat(p string) (FileInfo, error) {
	i, err := os.Lstat(p)
	if err != nil {
		return FileInfo{}, err
	}
	st, ok := i.Sys().(*syscall.Stat_t)
	if !ok {
		return FileInfo{}, errors.New("no owner")
	}
	return FileInfo{Mode: i.Mode(), UID: st.Uid, GID: st.Gid, Nlink: uint32(st.Nlink)}, nil
}
func (osFS) Mkdir(p string, perm os.FileMode) error { return os.Mkdir(p, perm) }
func (osFS) CreateFile(p string, perm os.FileMode) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	return f.Close()
}
func (osFS) Chown(p string, uid, gid int) error  { return os.Lchown(p, uid, gid) }
func (osFS) Chmod(p string, m os.FileMode) error { return os.Chmod(p, m) }
func (osFS) RemoveAll(p string) error            { return os.RemoveAll(p) }
func (osFS) LookupGroup(n string) (uint32, error) {
	g, err := user.LookupGroup(n)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseUint(g.Gid, 10, 32)
	return uint32(v), err
}
func (osFS) FreeBytes(p string) (uint64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(p, &s); err != nil {
		return 0, err
	}
	return s.Bavail * uint64(s.Bsize), nil
}

// Backing reads /proc/self/mountinfo (bounded) for the mount holding p: the one with the longest mount point that is a prefix of p.
func (osFS) Backing(p string) (string, []string, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	bestLen, fst := -1, ""
	var opts []string
	for n := 0; sc.Scan() && n < 20000; n++ {
		a, b, ok := strings.Cut(sc.Text(), " - ")
		if !ok {
			continue
		}
		fa, fb := strings.Fields(a), strings.Fields(b)
		if len(fa) < 6 || len(fb) < 3 {
			continue
		}
		mp := fa[4]
		if (p == mp || strings.HasPrefix(p, strings.TrimSuffix(mp, "/")+"/") || mp == "/") && len(mp) > bestLen {
			bestLen, fst = len(mp), fb[0]
			opts = append(strings.Split(fa[5], ","), strings.Split(fb[2], ",")...)
		}
	}
	if bestLen < 0 || sc.Err() != nil {
		return "", nil, errors.New("no mount found")
	}
	_ = filepath.Clean
	return fst, opts, nil
}

// OSWriteNew writes a file that must not exist yet: O_EXCL (never an existing file), O_NOFOLLOW (never through a link), the given mode whatever the umask is, synced.
func OSWriteNew(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(perm)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
