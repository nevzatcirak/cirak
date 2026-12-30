//go:build linux

package wsrun

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

// clean is `cirak-ws-run clean <cache|all>` (WS-CLEAN, ADR-038 A12): the removal of what a workspace's own tools made, run as the workspace's own uid in a short-lived container
// that mounts nothing but the directories to empty, each one directly under CleanMount. The Bridge's uid is only a named entry of those directories' lists, so a tool that made a
// directory 0755 (or Go's module cache, 0555 and 0444) leaves it a mask of r-x there and it cannot remove a thing below; the owner can always make its own directory writable again.
//
// For every directory directly under CleanMount, everything below it is removed and the directory itself is kept (it is the Bridge's, pinned, and it is the mount point). A link is
// removed as a link and never followed; a directory is made u+rwx through its own descriptor (an fchmod, never a path) before its entries are removed; an entry that is not this
// uid's and that it cannot remove is left and counted. The word says which provider call asked (the mounts decide what is emptied); any other command line is refused with 125 and
// nothing is touched. Exit 0: nothing is left; 1: something is left or the bound was reached (nothing is said of what or where).
func clean(argv []string, o Options) int {
	if len(argv) == 3 && argv[0] == CleanCommand && argv[1] == CleanAgent && plainEntry(argv[2]) {
		return cleanAgentUnder(CleanMount+"/work", argv[2], maxCleanEntries, maxCleanDepth, o)
	}
	if len(argv) != 2 || argv[0] != CleanCommand || (argv[1] != CleanCache && argv[1] != CleanAll) {
		return refuse(o)
	}
	return cleanUnder(CleanMount, maxCleanEntries, maxCleanDepth, o)
}

// cleanUnder empties every directory directly under top. It is the testable core of clean (a test passes a directory of its own and a small bound).
func cleanUnder(top string, bound, depth int, o Options) int {
	r, err := os.OpenRoot(top)
	if err != nil {
		return cleanFailed(o)
	}
	defer r.Close()
	names, err := readNames(r)
	if err != nil {
		return cleanFailed(o)
	}
	c := &cleaner{left: 0, bound: bound, depth: depth}
	for _, n := range names {
		li, err := r.Lstat(n)
		if err != nil || !li.IsDir() { // only the mounted directories are emptied; nothing else is ever under the mount point
			c.left++
			continue
		}
		sub, err := c.openDir(r, n, li)
		if err != nil {
			c.left++
			continue
		}
		c.empty(sub, 1)
		sub.Close()
	}
	if c.left != 0 || c.over {
		return cleanFailed(o)
	}
	return 0
}

// openDirHook is nil outside a test: a test sets it to swap the entry name between the look (Lstat) and the open ("open"), between the chmod of the retry and the second open
// ("reopen"), or between the fchmod and the walk's own root ("root"), and proves that what is walked is still the directory that was looked at (review #1989 P2-1).
var openDirHook func(stage, name string)

type cleaner struct {
	seen, bound, left int
	depth             int // the deepest level walked (a mounted directory is level 1): every level holds an open directory, so a deeper tree is left and counted
	over              bool
}

// openDir opens the directory name of r without following a link (it was looked at by Lstat, and what is opened must be that same directory), makes it u+rwx through the
// descriptor and returns it as a root of its own. A directory that is not this uid's keeps its mode (the fchmod fails; its entries are tried anyway). A directory whose owner bits
// lack `r` (0300, 0000) cannot be opened first: it is made u+rwx through r (Root.Chmod: inside the root, never a path out of it) and opened again, and what is opened is still
// checked to be the directory that was looked at.
func (c *cleaner) openDir(r *os.Root, name string, li fs.FileInfo) (*os.Root, error) {
	if openDirHook != nil {
		openDirHook("open", name)
	}
	f, err := r.OpenFile(name, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrPermission) && li.IsDir() && li.Mode().Perm()&0o500 != 0o500 {
		if cerr := r.Chmod(name, li.Mode().Perm()|0o700); cerr != nil {
			return nil, err
		}
		if openDirHook != nil {
			openDirHook("reopen", name)
		}
		f, err = r.OpenFile(name, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	}
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !os.SameFile(li, fi) {
		f.Close()
		return nil, errors.New("swapped")
	}
	_ = f.Chmod(fi.Mode().Perm() | 0o700)
	f.Close()
	if openDirHook != nil {
		openDirHook("root", name)
	}
	sub, err := r.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if si, err := sub.Stat("."); err != nil || !os.SameFile(fi, si) { // what is walked is the directory that was looked at and made writable, nothing put in its place
		sub.Close()
		return nil, errors.New("swapped")
	}
	return sub, nil
}

// empty removes every entry of the directory r, depth first. A link, a file, a FIFO, a socket or a device is unlinked as itself; a directory is opened, made u+rwx, emptied and
// removed. Every entry counts against the bound; past it nothing more is removed. A directory at the depth bound is not walked: it is left and counted.
func (c *cleaner) empty(r *os.Root, level int) {
	names, err := readNames(r)
	if err != nil {
		c.left++
		return
	}
	for _, n := range names {
		if c.seen++; c.seen > c.bound {
			c.over = true
			return
		}
		li, err := r.Lstat(n)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				c.left++
			}
			continue
		}
		if li.IsDir() {
			if level >= c.depth {
				c.left++
				continue
			}
			sub, err := c.openDir(r, n, li)
			if err != nil {
				c.left++
				continue
			}
			c.empty(sub, level+1)
			sub.Close()
			if c.over {
				return
			}
		}
		if err := r.Remove(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
			c.left++
		}
	}
}

// readNames lists a directory's entries in batches (a directory of millions of entries is not loaded at once more than the bound needs).
func readNames(r *os.Root) ([]string, error) {
	d, err := r.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	var out []string
	for {
		ents, err := d.ReadDir(1024)
		for _, e := range ents {
			out = append(out, e.Name())
		}
		if errors.Is(err, io.EOF) || (err == nil && len(ents) == 0) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func cleanFailed(o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: clean left something\n")
	}
	return 1
}

// plainEntry says name is one plain entry of a directory: not empty, not "." or "..", no slash and no NUL.
func plainEntry(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

// cleanAgentUnder is `clean agent <name>` (FIX-2530): the provider mounts the whole work directory at top and names the agent, so that no mount source is a path inside a directory an agent
// can write. The agent's directory is emptied and kept; an entry that is a link or a file is removed as itself (it is never followed); an agent that is not there has nothing to clean.
func cleanAgentUnder(top, name string, bound, depth int, o Options) int {
	if !plainEntry(name) {
		return refuse(o)
	}
	r, err := os.OpenRoot(top)
	if err != nil {
		return cleanFailed(o)
	}
	defer r.Close()
	li, err := r.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	if err != nil {
		return cleanFailed(o)
	}
	if !li.IsDir() {
		if r.Remove(name) != nil {
			return cleanFailed(o)
		}
		return 0
	}
	c := &cleaner{left: 0, bound: bound, depth: depth}
	sub, err := c.openDir(r, name, li)
	if err != nil {
		return cleanFailed(o)
	}
	c.empty(sub, 1)
	sub.Close()
	if c.left != 0 || c.over {
		return cleanFailed(o)
	}
	return 0
}
