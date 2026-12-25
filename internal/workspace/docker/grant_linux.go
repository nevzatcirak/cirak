//go:build linux

package docker

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// grantBefore is a test seam: it is called with the path (relative to the root) of every entry after it was listed and before it is looked up, which is where a hostile process of the
// container would swap it. Nil in production.
var grantBefore func(rel string)

// grantAfterLookup is a second seam: called with the path of a regular file after it was looked up and before it is opened. Nil in production.
var grantAfterLookup func(rel string)

// GrantTree changes the lists of the Bridge's own entries under root (including root) and returns how many it changed. max bounds the entries visited (0 means 1,000,000). See grant.go.
func GrantTree(root string, bridge, c uint32, max int) (int, error) {
	if c == 0 || c == bridge || !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return 0, errors.New("docker: a tree is granted by a clean absolute path and two different users")
	}
	if max <= 0 {
		max = 1_000_000
	}
	if i, err := os.Lstat(root); err != nil || !i.IsDir() {
		return 0, errors.New("docker: the root of a grant is a directory and not a link")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	g := &granter{bridge: bridge, c: c, max: max, dirList: WorkDefaultACL(bridge, c)}
	err = g.dir(r, ".")
	return g.changed, err
}

type granter struct {
	bridge, c uint32
	max, n    int
	changed   int
	dirList   ACL
}

func ownerOf(i fs.FileInfo) (uint32, bool) {
	st, ok := i.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

func (g *granter) set(f *os.File, def bool, a ACL) error {
	attr := aclAccessAttr
	if def {
		attr = aclDefaultAttr
	}
	return unix.Fsetxattr(int(f.Fd()), attr, a.Encode(), 0)
}

// dir applies the list to the directory r names (opened by its descriptor) and walks its entries.
func (g *granter) dir(r *os.Root, rel string) error {
	d, err := r.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	i, err := d.Stat()
	if err != nil {
		return err
	}
	if uid, ok := ownerOf(i); ok && uid == g.bridge && i.IsDir() && i.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) == 0 {
		if err := g.set(d, false, g.dirList); err != nil {
			return err
		}
		if err := g.set(d, true, g.dirList); err != nil {
			return err
		}
		g.changed++
	}
	for {
		ents, err := d.ReadDir(256) // in batches: a directory of millions of entries is not loaded at once
		for _, e := range ents {
			name := e.Name()
			if g.n++; g.n > g.max {
				return ErrGrantTooMany
			}
			if grantBefore != nil {
				grantBefore(filepath.Join(rel, name))
			}
			if err := g.entry(r, rel, name); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (g *granter) entry(r *os.Root, rel, name string) error {
	li, err := r.Lstat(name) // a link is looked at, not followed
	if err != nil {
		return err
	}
	if li.Mode()&fs.ModeSymlink != 0 || (!li.IsDir() && !li.Mode().IsRegular()) {
		return nil
	}
	if li.IsDir() {
		sub, err := r.OpenRoot(name)
		if err != nil {
			return err
		}
		defer sub.Close()
		// what was opened must be what was looked up: a directory swapped for a link to another directory is refused here
		f, err := sub.Open(".")
		if err != nil {
			return err
		}
		si, err := f.Stat()
		f.Close()
		if err != nil {
			return err
		}
		if !os.SameFile(li, si) {
			return ErrGrantSwapped
		}
		return g.dir(sub, filepath.Join(rel, name))
	}
	uid, ok := ownerOf(li)
	if !ok || uid != g.bridge || li.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return nil // another user's: left as it is
	}
	if grantAfterLookup != nil {
		grantAfterLookup(filepath.Join(rel, name))
	}
	// O_NOFOLLOW: a last component swapped for a link is refused by the kernel; O_NONBLOCK: one swapped for a FIFO does not block the walk
	f, err := r.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(li, fi) || !fi.Mode().IsRegular() {
		return ErrGrantSwapped
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || uint64(st.Nlink) != 1 { // on the descriptor, not on the name: a link made after the lookup is seen too
		return ErrGrantLinked
	}
	perm := PermR | PermW
	if fi.Mode().Perm()&0o100 != 0 {
		perm |= PermX
	}
	list := ACL{{ACLUserObj, perm, 0}, {ACLUser, perm, g.bridge}, {ACLUser, perm, g.c}, {ACLGroupObj, 0, 0}, {ACLMask, perm, 0}, {ACLOther, 0, 0}}
	if err := g.set(f, false, list); err != nil {
		return err
	}
	g.changed++
	return nil
}
