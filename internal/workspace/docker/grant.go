package docker

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// CONTAINER-UID (task #1763, item 4): what the Bridge itself writes into a workspace's `work/` (a clone, a file it puts there) is the Bridge's own, and git makes it 0644 and 0444 and
// its directories 0755. Under the default list of `work/` the mask of such a file is the group bits of that mode, so the container's user, named with rwx, would get r-- (or r-x): it
// could not write what the Bridge wrote. GrantTree sets, on every file and directory of a tree that belongs to the Bridge, the exact list the container's user and the Bridge need,
// whatever the mode was: files rw- (and x where the owner has it) for both, directories rwx for both with the same default list, no group, nothing for others. Files that belong to
// anybody else (the container's own) are not touched, and a link is never followed, never changed and never entered.
//
// Precondition (stated, not checked): the workspace is not running, or at least nothing in the tree is being swapped: a path that a process of the container replaces with a link between
// the walk's stat and the write meets the file system's own refusal (the write is on the path and a list cannot be set through a link by the Bridge's own call on this system), which ends the
// walk with an error; it never grants through a link. It is for a clone made before the first start.

// ErrGrantTooMany is a tree with more entries than the caller allowed.
var ErrGrantTooMany = errors.New("docker: the tree has too many entries")

// GrantTree changes the lists of the Bridge's own entries under root (including root) and returns how many it changed. max bounds the entries visited (0 means 1,000,000).
func GrantTree(f FS, root string, bridge, c uint32, max int) (int, error) {
	if c == 0 || c == bridge || !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return 0, errors.New("docker: a tree is granted by a clean absolute path and two different users")
	}
	if max <= 0 {
		max = 1_000_000
	}
	n, changed := 0, 0
	dirList := WorkDefaultACL(bridge, c)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > max {
			return ErrGrantTooMany
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // never followed (WalkDir does not enter a link), never changed
		}
		i, err := f.Lstat(p)
		if err != nil {
			return err
		}
		if i.Mode&os.ModeSymlink != 0 || i.UID != bridge || i.Mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || (!i.Mode.IsDir() && !i.Mode.IsRegular()) {
			return nil // another user's, or not a plain file or directory: left as it is
		}
		if i.Mode.IsDir() {
			if err := f.SetACL(p, false, dirList); err != nil {
				return err
			}
			if err := f.SetACL(p, true, dirList); err != nil {
				return err
			}
			changed++
			return nil
		}
		perm := PermR | PermW
		if i.Mode.Perm()&0o100 != 0 {
			perm |= PermX
		}
		fileList := ACL{{ACLUserObj, perm, 0}, {ACLUser, perm, bridge}, {ACLUser, perm, c}, {ACLGroupObj, 0, 0}, {ACLMask, perm, 0}, {ACLOther, 0, 0}}
		if err := f.SetACL(p, false, fileList); err != nil {
			return err
		}
		changed++
		return nil
	})
	return changed, err
}
