package docker

import "errors"

// CONTAINER-UID (task #1763, item 4; reworked by task #1777 after review #1772 P2-1): what the Bridge itself writes into a workspace's `work/` (a clone, a file it puts there) is the
// Bridge's own, and git makes it 0644 and 0444 and its directories 0755. Under the default list of `work/` the mask of such a file is the group bits of that mode, so the container's
// user, named with rwx, would get r-- (or r-x): it could not write what the Bridge wrote. GrantTree sets, on every file and directory of a tree that belongs to the Bridge, the exact
// list the container's user and the Bridge need, whatever the mode was: files rw- (and x where the owner has it) for both, directories rwx for both with the same default list, no group,
// nothing for others. Files that belong to anybody else (the container's own) are not touched.
//
// How a swap is refused (the contract, in place of the earlier "the file system refuses it", which was wrong: a path-based setxattr protects the LAST component only, so a directory
// above it swapped for a link was followed): the walk holds a directory descriptor for every directory it enters (`os.Root`, `openat`), looks each entry up relative to that descriptor
// without following a link, opens it with O_NOFOLLOW, compares what it opened with what it looked up (`SameFile`, owner, type) and sets the list **on the open descriptor**
// (`fsetxattr`), never on a path. A swap of any component, at any depth, is therefore either not seen at all (the descriptor still names the old object) or ends the walk with an error;
// nothing a link points to is ever opened for a list. A link is never followed, never changed and never entered. The workspace need not be stopped for this to hold; it is still meant
// for a clone made before the first start, and nothing calls it yet.

// ErrGrantTooMany is a tree with more entries than the caller allowed.
var ErrGrantTooMany = errors.New("docker: the tree has too many entries")

// ErrGrantSwapped is an entry that changed between its lookup and its opening: the walk stops.
var ErrGrantSwapped = errors.New("docker: an entry changed while the tree was walked")

// ErrGrantLinked is a regular file with more than one link: its inode has another name (WP2, ADR-022 A1 section 5), so a list set on it would also land on that name. The walk stops and
// the file is not changed.
var ErrGrantLinked = errors.New("docker: a file of the tree has more than one link")
