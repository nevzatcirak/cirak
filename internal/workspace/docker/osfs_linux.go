//go:build linux

package docker

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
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
	fi := FileInfo{Mode: i.Mode(), UID: st.Uid, GID: st.Gid, Nlink: uint32(st.Nlink)}
	if i.Mode()&os.ModeSymlink == 0 { // a link has no list of its own and is refused by every check anyway
		fi.Access, fi.ACLUnknown = readACL(p, aclAccessAttr, fi.ACLUnknown)
		if i.IsDir() {
			fi.Default, fi.ACLUnknown = readACL(p, aclDefaultAttr, fi.ACLUnknown)
		}
	}
	return fi, nil
}

// the two reads, as variables so that a test can make them fail or answer what no file system holds (review #1673 P3-3)
var (
	lgetxattr = unix.Lgetxattr
	fgetxattr = unix.Fgetxattr
)

const (
	aclAccessAttr  = "system.posix_acl_access"
	aclDefaultAttr = "system.posix_acl_default"
)

// readACL reads one list without following a link. No attribute (ENODATA) and a file system that has no lists (ENOTSUP) are "none"; anything else, or an attribute that is not a
// list, marks the answer unknown, which every check that needs a list refuses.
func readACL(p, attr string, unknown bool) (ACL, bool) {
	buf := make([]byte, aclHeaderSize+maxACLEntries*aclEntrySize)
	n, err := lgetxattr(p, attr, buf)
	switch {
	case errors.Is(err, unix.ENODATA), errors.Is(err, unix.ENOTSUP):
		return nil, unknown
	case err != nil:
		return nil, true
	}
	a, derr := DecodeACL(buf[:n])
	if derr != nil {
		return nil, true
	}
	return a, unknown
}

// SetACL writes a list the Bridge owns the path of: Lsetxattr never follows a link. The kernel moves the mode's group bits to the list's mask.
func (osFS) SetACL(p string, def bool, a ACL) error {
	attr := aclAccessAttr
	if def {
		attr = aclDefaultAttr
	}
	return unix.Lsetxattr(p, attr, a.Encode(), 0)
}

// ACLSupported probes the file system holding p (or its nearest existing ancestor) by asking for a list: "none" and a list are both support, ENOTSUP is not.
func (osFS) ACLSupported(p string) error {
	for q := filepath.Clean(p); ; q = filepath.Dir(q) {
		if _, err := os.Lstat(q); err == nil {
			buf := make([]byte, 1)
			_, err := unix.Lgetxattr(q, aclAccessAttr, buf)
			switch {
			case err == nil, errors.Is(err, unix.ENODATA), errors.Is(err, unix.ERANGE):
				return nil
			}
			return errors.New("the file system holds no POSIX access lists")
		}
		if q == filepath.Dir(q) {
			return errors.New("no existing directory")
		}
	}
}
func (osFS) Mkdir(p string, perm os.FileMode) error { return os.Mkdir(p, perm) }
func (osFS) WriteFile(p string, data []byte, perm os.FileMode) error {
	return OSWriteFile(p, data, perm)
}

func (osFS) CreateFile(p string, perm os.FileMode) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	return f.Close()
}
func (osFS) Chmod(p string, m os.FileMode) error { return os.Chmod(p, m) }
func (osFS) RemoveAll(p string) error            { return os.RemoveAll(p) }
func (osFS) FreeBytes(p string) (uint64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(p, &s); err != nil {
		return 0, err
	}
	return s.Bavail * uint64(s.Bsize), nil
}

// TotalBytes is the size of the file system holding p (SPLIT-1: the default of workspace.host_disk_gib).
func TotalBytes(p string) (uint64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(p, &s); err != nil {
		return 0, err
	}
	return s.Blocks * uint64(s.Bsize), nil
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

// ReadACLFile reads the access and the default list of an open directory by its descriptor (never a path, so nothing can be swapped between the check and the read). unknown is set
// when either could not be read; no list is nil.
func ReadACLFile(f *os.File) (access, def ACL, unknown bool) {
	read := func(attr string) (ACL, bool) {
		buf := make([]byte, aclHeaderSize+maxACLEntries*aclEntrySize)
		n, err := fgetxattr(int(f.Fd()), attr, buf)
		switch {
		case errors.Is(err, unix.ENODATA), errors.Is(err, unix.ENOTSUP):
			return nil, false
		case err != nil:
			return nil, true
		}
		a, derr := DecodeACL(buf[:n])
		return a, derr != nil
	}
	var ua, ud bool
	access, ua = read(aclAccessAttr)
	def, ud = read(aclDefaultAttr)
	return access, def, ua || ud
}

// TreeBytes totals the size of the regular files below p (a link is counted as itself and never followed, a directory by its own entry); it stops once the sum is above limit
// (HOME-CACHE: a cache that is full needs no exact total). It visits at most maxTreeEntries entries (past them: ErrTreeTooLarge with the sum so far) and stops when ctx is done.
func (osFS) TreeBytes(ctx context.Context, p string, limit int64) (int64, error) {
	var total int64
	entries := 0
	err := filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if entries++; entries > maxTreeEntries {
			return ErrTreeTooLarge // R1895-B P3-1: a bound on the entries one walk visits, whatever their size
		}
		if entries%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed while it was read
			}
			return err
		}
		i, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if i.Mode().IsRegular() {
			total += i.Size()
		}
		if limit > 0 && total >= limit {
			return fs.SkipAll
		}
		return nil
	})
	return total, err
}

// ClearDir removes everything inside the directory p and keeps p itself; a link inside is removed as a link and never followed.
func (osFS) ClearDir(p string) error {
	es, err := os.ReadDir(p)
	if err != nil {
		return err
	}
	for _, e := range es {
		if err := os.RemoveAll(filepath.Join(p, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
