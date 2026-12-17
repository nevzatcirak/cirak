//go:build unix

package claudewire

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"golang.org/x/sys/unix"
)

const dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// target is one removal target: the directory fd it lives in, its name there and its path relative to the configuration directory.
type target struct {
	parent int
	name   string
	rel    string
	dir    bool
	exists bool
}

// opened is the admitted chain walked fd-relative: the configuration directory, projects/<name>, and the targets found under them.
type opened struct {
	root    string
	dev     uint64
	fds     []int
	targets []target // the directories first, the transcript last
}

func (o *opened) close() {
	for _, fd := range o.fds {
		_ = unix.Close(fd)
	}
}

// CheckRemoval is the read-only half of RemoveSession: it walks the admitted chain and every target exactly as the removal will, and
// returns the refusal the removal would return before its first unlink (nil when the removal may proceed). It unlinks nothing.
func CheckRemoval(a claudecode.Admitted) error {
	o, err := openForRemoval(a)
	if err != nil {
		return err
	}
	o.close()
	return nil
}

// RemoveSession removes the session's data (remove.go). Every refusal (claudecode.ErrChainChanged, claudecode.ErrUnsafeComponent, claudecode.ErrRemovalBound) comes before the
// first unlink. onUnlink, when set, is told the absolute path of each entry just before it is unlinked. After the attempt every target is
// read again: Removed lists those now absent, Present counts those still present or unreadable; an error after the first unlink stops the
// removal (nothing is retried) and is returned with that proof.
func RemoveSession(a claudecode.Admitted, onUnlink func(string)) (claudecode.Removal, error) {
	o, err := openForRemoval(a)
	if err != nil {
		return claudecode.Removal{}, err
	}
	defer o.close()
	res := claudecode.Removal{ConfigRoot: o.root}
	var rmErr error
	for _, t := range o.targets {
		if !t.exists {
			continue
		}
		abs := o.root + "/" + t.rel
		if t.dir {
			rmErr = removeTree(t.parent, t.name, abs, o.dev, onUnlink)
		} else {
			if onUnlink != nil {
				onUnlink(abs)
			}
			rmErr = unix.Unlinkat(t.parent, t.name, 0)
		}
		if rmErr != nil {
			break
		}
	}
	for _, t := range o.targets {
		if !t.exists {
			continue
		}
		var st unix.Stat_t
		if err := unix.Fstatat(t.parent, t.name, &st, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, unix.ENOENT) {
			res.Removed = append(res.Removed, t.rel)
		} else {
			res.Present++
		}
	}
	return res, rmErr
}

// openForRemoval walks "/" to projects/<name> fd-relative with O_NOFOLLOW, each component checked against the admitted chain, verifies the
// transcript, resolves every target and walks the target directories within the bounds.
func openForRemoval(a claudecode.Admitted) (*opened, error) {
	root, ok := a.ConfigRoot()
	links := a.Chain()
	if !ok || len(links) == 0 {
		return nil, fmt.Errorf("%w: no admitted chain to remove under", claudecode.ErrChainChanged)
	}
	chain := make(map[string]claudecode.ChainLink, len(links))
	for _, l := range links {
		chain[l.Path] = l
	}
	nameDir := path.Dir(a.Transcript)
	o := &opened{root: root}
	fd, err := unix.Open("/", dirFlags&^unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: /", claudecode.ErrChainChanged)
	}
	o.fds = append(o.fds, fd)
	var rst unix.Stat_t
	if l, ok := chain["/"]; !ok || unix.Fstat(fd, &rst) != nil || uint64(rst.Dev) != l.Dev || uint64(rst.Ino) != l.Ino { //nolint:unconvert
		o.close()
		return nil, fmt.Errorf("%w: /", claudecode.ErrChainChanged)
	}
	cur, cfgFD := "", -1
	for _, comp := range strings.Split(strings.TrimPrefix(nameDir, "/"), "/") {
		cur += "/" + comp
		l, recorded := chain[cur]
		if !recorded {
			o.close()
			return nil, fmt.Errorf("%w: %s is not in the admitted chain", claudecode.ErrChainChanged, cur)
		}
		next, err := unix.Openat(fd, comp, dirFlags, 0)
		if err != nil {
			o.close()
			if l.Kind == fs.ModeSymlink {
				return nil, fmt.Errorf("%w: %s is a symlink", claudecode.ErrUnsafeComponent, cur)
			}
			return nil, fmt.Errorf("%w: %s", claudecode.ErrChainChanged, cur)
		}
		o.fds = append(o.fds, next)
		var st unix.Stat_t
		if err := unix.Fstat(next, &st); err != nil || l.Kind != fs.ModeDir || uint64(st.Dev) != l.Dev || uint64(st.Ino) != l.Ino { //nolint:unconvert
			o.close()
			return nil, fmt.Errorf("%w: %s", claudecode.ErrChainChanged, cur)
		}
		fd = next
		if cur == root {
			cfgFD, o.dev = next, uint64(st.Dev) //nolint:unconvert
		}
	}
	if cfgFD < 0 {
		o.close()
		return nil, fmt.Errorf("%w: the configuration directory is not on the chain", claudecode.ErrChainChanged)
	}
	nameFD := fd
	// the transcript: a regular file with the admitted identity
	tl, recorded := chain[a.Transcript]
	var st unix.Stat_t
	if err := unix.Fstatat(nameFD, a.UUID+".jsonl", &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || !recorded || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		uint64(st.Dev) != tl.Dev || uint64(st.Ino) != tl.Ino { //nolint:unconvert
		o.close()
		return nil, fmt.Errorf("%w: the transcript", claudecode.ErrChainChanged)
	}
	projRel := "projects/" + a.Name + "/"
	dirs := []target{{parent: nameFD, name: a.UUID, rel: projRel + a.UUID, dir: true}}
	for _, d := range claudecode.SessionDirs {
		pfd, err := unix.Openat(cfgFD, d, dirFlags, 0)
		switch {
		case errors.Is(err, unix.ENOENT):
			continue // no such store directory: nothing of this session in it
		case err != nil:
			o.close()
			return nil, fmt.Errorf("%w: %s", claudecode.ErrUnsafeComponent, d)
		}
		o.fds = append(o.fds, pfd)
		if err := unix.Fstat(pfd, &st); err != nil || uint64(st.Dev) != o.dev { //nolint:unconvert
			o.close()
			return nil, fmt.Errorf("%w: %s is on another device", claudecode.ErrUnsafeComponent, d)
		}
		dirs = append(dirs, target{parent: pfd, name: a.UUID, rel: d + "/" + a.UUID, dir: true})
	}
	budget := claudecode.RemoveMaxEntries
	for i := range dirs {
		t := &dirs[i]
		err := unix.Fstatat(t.parent, t.name, &st, unix.AT_SYMLINK_NOFOLLOW)
		switch {
		case errors.Is(err, unix.ENOENT):
			continue
		case err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || uint64(st.Dev) != o.dev: //nolint:unconvert
			o.close()
			return nil, fmt.Errorf("%w: %s", claudecode.ErrUnsafeComponent, t.rel)
		}
		if err := walkTree(t.parent, t.name, o.dev, 0, &budget); err != nil {
			o.close()
			return nil, err
		}
		t.exists = true
	}
	o.targets = append(dirs, target{parent: nameFD, name: a.UUID + ".jsonl", rel: projRel + a.UUID + ".jsonl", exists: true})
	return o, nil
}

// names lists a directory fd's entries without consuming the fd.
func names(fd int) ([]string, error) {
	dup, err := unix.Dup(fd)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "dir")
	defer f.Close()
	return f.Readdirnames(-1)
}

// walkTree checks a target directory within the bounds: every subdirectory opens O_NOFOLLOW on the store's device.
func walkTree(parent int, name string, dev uint64, depth int, budget *int) error {
	if depth > claudecode.RemoveMaxDepth {
		return claudecode.ErrRemovalBound
	}
	fd, err := unix.Openat(parent, name, dirFlags, 0)
	if err != nil {
		return fmt.Errorf("%w: %s", claudecode.ErrUnsafeComponent, name)
	}
	defer unix.Close(fd)
	entries, err := names(fd)
	if err != nil {
		return fmt.Errorf("%w: %s cannot be listed", claudecode.ErrUnsafeComponent, name)
	}
	for _, n := range entries {
		if *budget--; *budget < 0 {
			return claudecode.ErrRemovalBound
		}
		var st unix.Stat_t
		if err := unix.Fstatat(fd, n, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("%w: %s", claudecode.ErrUnsafeComponent, n)
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			continue
		}
		if uint64(st.Dev) != dev { //nolint:unconvert
			return fmt.Errorf("%w: a mount inside the session's data", claudecode.ErrUnsafeComponent)
		}
		if err := walkTree(fd, n, dev, depth+1, budget); err != nil {
			return err
		}
	}
	return nil
}

// removeTree empties and removes one directory fd-relative: a subdirectory (same device, opened O_NOFOLLOW) recursively, any other entry
// (a symlink included) by unlinkat, never followed.
func removeTree(parent int, name, abs string, dev uint64, onUnlink func(string)) error {
	fd, err := unix.Openat(parent, name, dirFlags, 0)
	if err != nil {
		return err
	}
	entries, err := names(fd)
	if err != nil {
		_ = unix.Close(fd)
		return err
	}
	for _, n := range entries {
		var st unix.Stat_t
		if err := unix.Fstatat(fd, n, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			_ = unix.Close(fd)
			return err
		}
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			if uint64(st.Dev) != dev { //nolint:unconvert
				_ = unix.Close(fd)
				return claudecode.ErrUnsafeComponent
			}
			if err := removeTree(fd, n, abs+"/"+n, dev, onUnlink); err != nil {
				_ = unix.Close(fd)
				return err
			}
			continue
		}
		if onUnlink != nil {
			onUnlink(abs + "/" + n)
		}
		if err := unix.Unlinkat(fd, n, 0); err != nil {
			_ = unix.Close(fd)
			return err
		}
	}
	_ = unix.Close(fd)
	if onUnlink != nil {
		onUnlink(abs)
	}
	return unix.Unlinkat(parent, name, unix.AT_REMOVEDIR)
}
