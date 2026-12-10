//go:build unix

package security

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// ADR-032 S1 (item 3, D54): the private path chain. A private leaf does not help when a group member can rename one of its
// ancestors, so every component from the root down to the leaf is checked by one shared helper (config check, doctor, init, the
// writer lock directory, the overlay directory and the console gate secret), and the rules cannot drift.
//
// The rule is the classic secure-path rule: a component must be owned by the user or by root (root can change any path anyway) and
// must not be group- or other-writable, except a sticky root-owned directory such as /tmp (sticky prevents a rename of another
// user's entry). A symbolic link is refused and never followed, except a root-owned link in a clean root-owned parent (a system
// layout such as /var -> /private/var): its text is read once and its target is walked from the root, hop by hop, with the same rules. A component that cannot be inspected is an
// issue, never a skip. Only metadata is read; no file is opened.

// Issue kinds (a closed set).
const (
	ChainWritable  = "group_or_other_writable"
	ChainNotDir    = "not_a_directory"
	ChainSymlink   = "symlink"
	ChainNotOwned  = "not_owned"
	ChainLeafMode  = "leaf_mode"
	ChainUninspect = "cannot_inspect"
)

// maxChainLinks bounds the system symlinks one check resolves (in total, across nested links).
const maxChainLinks = 8

// ChainIssue is one offending component. Fixable is true only for a directory owned by the user whose only fault is group or other
// write: `cirak doctor --fix` may remove those bits (go-w) and nothing else. Owner is the component's owner uid.
type ChainIssue struct {
	Path    string
	Kind    string
	Mode    fs.FileMode
	Owner   uint32
	Fixable bool
	Leaf    bool
	Note    string
}

// ChainOptions configures one check. PrivateLeaf also requires the leaf to be owned by the user with mode 0700. Owner, PrivateGroup and
// Lstat are hooks for tests; nil uses os.Lstat, the file's own stat and the account database.
type ChainOptions struct {
	PrivateLeaf  bool
	Owner        func(path string, info fs.FileInfo) (uint32, bool)
	PrivateGroup func(path string, info fs.FileInfo) bool
	Lstat        func(path string) (fs.FileInfo, error)
}

// ChainError is the refusal a caller returns for a chain with issues: it names every offending component and, when one of them is
// fixable, the exact command that fixes it.
type ChainError struct{ Issues []ChainIssue }

func (e *ChainError) Error() string {
	parts := make([]string, 0, len(e.Issues)+1)
	fixable := false
	for _, i := range e.Issues {
		parts = append(parts, i.String())
		fixable = fixable || i.Fixable
	}
	if fixable {
		parts = append(parts, "fix the components you own with: cirak doctor --fix")
	}
	return strings.Join(parts, "; ")
}

// String is the one-line description of an issue.
func (i ChainIssue) String() string {
	switch i.Kind {
	case ChainWritable:
		s := fmt.Sprintf("%s is group- or other-writable (mode %04o)", i.Path, i.Mode.Perm())
		if !i.Fixable {
			s += " (not yours; ask its owner)"
		}
		if i.Note != "" {
			s += " (" + i.Note + ")"
		}
		return s
	case ChainNotOwned:
		if i.Leaf {
			return i.Path + " must be owned by the service user"
		}
		return fmt.Sprintf("%s is owned by uid %d, neither you nor root (not yours; ask its owner)", i.Path, i.Owner)
	case ChainSymlink:
		return i.Path + " is a symbolic link (refused, never followed)"
	case ChainNotDir:
		return i.Path + " is not a directory"
	case ChainLeafMode:
		return i.Path + " must have mode 0700"
	default:
		return i.Path + " cannot be inspected"
	}
}

// CheckPrivateChain checks every component of path from the root to the leaf for uid. exists is false when a component (or the leaf)
// does not exist; the issues found above it are still returned. err is only for a path that is not absolute and clean.
func CheckPrivateChain(path string, uid int, opt ChainOptions) (issues []ChainIssue, exists bool, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, false, errors.New("the private path chain needs an absolute, clean path")
	}
	if opt.Owner == nil {
		opt.Owner = statOwner
	}
	if opt.PrivateGroup == nil {
		opt.PrivateGroup = privateGroup
	}
	if opt.Lstat == nil {
		opt.Lstat = os.Lstat
	}
	issues, exists = walkChain(path, uid, opt)
	return dedupeIssues(issues), exists, nil
}

func components(path string) []string {
	out := []string{"/"}
	cur := "/"
	for _, name := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if name == "" {
			continue
		}
		cur = filepath.Join(cur, name)
		out = append(out, cur)
	}
	return out
}

func walkChain(path string, uid int, opt ChainOptions) ([]ChainIssue, bool) {
	// The walk resolves one component at a time, like the kernel (R950-FIX-2, A #957 N1). cur is always a directory the walk has
	// inspected and found to be a real directory, so "." is ignored and ".." moves to cur's parent, which the walk has also inspected
	// (every ancestor of cur was walked first). An allowed root-owned link is read ONCE and its text is pushed in front of the remaining
	// components: an absolute text restarts at "/", a relative text continues from the link's directory. Nothing is ever collapsed
	// lexically, so a ".." after a link applies to the link's resolved target, and that link is inspected first.
	var issues []ChainIssue
	queue := splitComponents(path)
	cur := "/"
	clean := map[string]bool{"/": true}
	links := 0
	// "/" itself is checked like any other component.
	if done, iss, exists := checkComponent("/", len(queue) == 0, uid, opt, &issues, clean); done {
		return iss, exists
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		c := filepath.Join(cur, name)
		leaf := len(queue) == 0
		info, err := opt.Lstat(c)
		if errors.Is(err, fs.ErrNotExist) {
			return issues, false
		}
		if err != nil {
			return append(issues, ChainIssue{Path: c, Kind: ChainUninspect, Leaf: leaf}), true
		}
		owner, ok := opt.Owner(c, info)
		if !ok {
			return append(issues, ChainIssue{Path: c, Kind: ChainUninspect, Leaf: leaf}), true
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if owner == 0 && clean[cur] && links < maxChainLinks {
				target, err := os.Readlink(c)
				if err != nil || target == "" {
					return append(issues, ChainIssue{Path: c, Kind: ChainUninspect, Leaf: leaf}), true
				}
				links++
				if filepath.IsAbs(target) {
					cur = "/"
				}
				queue = append(splitComponents(target), queue...)
				continue
			}
			return append(issues, ChainIssue{Path: c, Kind: ChainSymlink, Mode: info.Mode(), Owner: owner, Leaf: leaf}), true
		}
		if done, iss, exists := checkInfo(c, info, owner, leaf, uid, opt, &issues, clean); done {
			return iss, exists
		}
		cur = c
	}
	// The private-leaf rules apply to the directory the walk ENDED on (R950-FIX-3, A #966 finding 2): a link text that ends in "." or ".." leaves
	// cur on a directory the loop inspected as an ancestor, never as the leaf.
	if opt.PrivateLeaf {
		info, err := opt.Lstat(cur)
		if err != nil {
			return append(issues, ChainIssue{Path: cur, Kind: ChainUninspect, Leaf: true}), true
		}
		owner, ok := opt.Owner(cur, info)
		if !ok {
			return append(issues, ChainIssue{Path: cur, Kind: ChainUninspect, Leaf: true}), true
		}
		issues = leafRules(cur, info, owner, uid, issues)
	}
	return issues, true
}

// leafRules adds the private-leaf issues of the final directory: owned by uid, and mode 0700 once group and other write are removed. A component that
// is not trusted at all was already named not_owned by checkInfo.
func leafRules(c string, info fs.FileInfo, owner uint32, uid int, issues []ChainIssue) []ChainIssue {
	trusted := owner == uint32(uid) || owner == 0
	if trusted && owner != uint32(uid) {
		issues = append(issues, ChainIssue{Path: c, Kind: ChainNotOwned, Mode: info.Mode(), Owner: owner, Leaf: true})
	}
	if info.Mode().Perm()&^0o022 != 0o700 {
		issues = append(issues, ChainIssue{Path: c, Kind: ChainLeafMode, Mode: info.Mode(), Owner: owner, Leaf: true})
	}
	return issues
}

func splitComponents(p string) []string {
	var out []string
	for _, n := range strings.Split(p, "/") {
		if n != "" {
			out = append(out, n)
		}
	}
	return out
}

// checkComponent lstats one path and applies checkInfo (used for "/").
func checkComponent(c string, leaf bool, uid int, opt ChainOptions, issues *[]ChainIssue, clean map[string]bool) (bool, []ChainIssue, bool) {
	info, err := opt.Lstat(c)
	if errors.Is(err, fs.ErrNotExist) {
		return true, *issues, false
	}
	if err != nil {
		return true, append(*issues, ChainIssue{Path: c, Kind: ChainUninspect, Leaf: leaf}), true
	}
	owner, ok := opt.Owner(c, info)
	if !ok {
		return true, append(*issues, ChainIssue{Path: c, Kind: ChainUninspect, Leaf: leaf}), true
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return true, append(*issues, ChainIssue{Path: c, Kind: ChainSymlink, Mode: info.Mode(), Owner: owner, Leaf: leaf}), true
	}
	return checkInfo(c, info, owner, leaf, uid, opt, issues, clean)
}

// checkInfo applies the directory rules to one inspected component that is not a symlink. done is true when the walk must stop (a
// component that is not a directory); clean[c] records whether c is a clean parent for an allowed root-owned link.
func checkInfo(c string, info fs.FileInfo, owner uint32, leaf bool, uid int, opt ChainOptions, issues *[]ChainIssue, clean map[string]bool) (bool, []ChainIssue, bool) {
	if !info.IsDir() {
		return true, append(*issues, ChainIssue{Path: c, Kind: ChainNotDir, Mode: info.Mode(), Owner: owner, Leaf: leaf}), true
	}
	perm := info.Mode().Perm()
	trusted := owner == uint32(uid) || owner == 0
	ok := true
	if !trusted {
		*issues = append(*issues, ChainIssue{Path: c, Kind: ChainNotOwned, Mode: info.Mode(), Owner: owner, Leaf: leaf})
		ok = false
	}
	// a sticky root-owned directory (/tmp) is exempt; a private leaf is held to its own mode rule below
	if perm&0o022 != 0 && trusted && !(info.Mode()&fs.ModeSticky != 0 && owner == 0) {
		i := ChainIssue{Path: c, Kind: ChainWritable, Mode: info.Mode(), Owner: owner, Fixable: owner == uint32(uid), Leaf: leaf}
		if perm&0o002 == 0 && opt.PrivateGroup(c, info) {
			i.Note = "a single-member private group makes this harmless in practice, but the rule is no group write"
		}
		*issues = append(*issues, i)
		ok = false
	}
	clean[c] = ok
	return false, *issues, true
}

func dedupeIssues(in []ChainIssue) []ChainIssue {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, i := range in {
		k := i.Path + "\x00" + i.Kind
		if !seen[k] {
			seen[k] = true
			out = append(out, i)
		}
	}
	return out
}

func statOwner(_ string, info fs.FileInfo) (uint32, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint32(st.Uid), true
}

// privateGroup reports whether the component's group is its owner's own primary group of the same name (a user private group). It is
// only a note: the component is flagged either way.
func privateGroup(_ string, info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	u, err := user.LookupId(strconv.FormatUint(uint64(st.Uid), 10))
	if err != nil {
		return false
	}
	g, err := user.LookupGroupId(strconv.FormatUint(uint64(st.Gid), 10))
	return err == nil && u.Gid == g.Gid && u.Username == g.Name
}

// fixHook runs between the check and the change of FixGoW (tests only: it swaps the component to prove the change follows the checked
// descriptor, not the path).
var fixHook func()

// FixGoW removes group and other write from one directory owned by uid, and nothing else (the owner's bits, the other bits and the
// special bits stay; never 0700). It opens the path one component at a time with O_NOFOLLOW|O_DIRECTORY (no symlinked ancestor or leaf is
// followed), checks the descriptor and changes the same descriptor with fchmod: a component swapped for a symlink between the check and the change is never followed. A symlink, a
// non-directory and a component of another owner are refused.
func FixGoW(path string, uid int) (before, after fs.FileMode, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return 0, 0, fmt.Errorf("%s: refused (the path must be absolute and clean)", path)
	}
	fd, err := openNoFollow(path)
	if err != nil {
		return 0, 0, fmt.Errorf("%s: refused (not a directory, a symbolic link in the path, or inaccessible)", path)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, 0, fmt.Errorf("%s: cannot be inspected", path)
	}
	if st.Uid != uint32(uid) {
		return 0, 0, fmt.Errorf("%s: not yours (owned by uid %d); ask its owner", path, st.Uid)
	}
	before = unixMode(uint32(st.Mode))
	if fixHook != nil {
		fixHook()
	}
	if err := unix.Fchmod(fd, uint32(st.Mode)&0o7777&^0o022); err != nil {
		return before, before, fmt.Errorf("%s: chmod go-w failed: %v", path, err)
	}
	if err := unix.Fstat(fd, &st); err != nil {
		return before, before, fmt.Errorf("%s: cannot be re-inspected", path)
	}
	return before, unixMode(uint32(st.Mode)), nil
}

// FixPrivate removes every group and other permission bit from one directory (dir) or one regular file owned by uid, and nothing else (the owner's
// bits and the special bits stay). Like FixGoW it walks to the parent without following a link, opens the leaf with O_NOFOLLOW (a symbolic link, a
// file where a directory was named and the other way round are refused) and changes the descriptor it checked with fchmod, so a leaf swapped for a
// link between the check and the change is never followed. It returns the permission bits before and after (task #1090: the OpenCode data directory
// and its database files).
func FixPrivate(path string, uid int, dir bool) (before, after fs.FileMode, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return 0, 0, fmt.Errorf("%s: refused (the path must be absolute and clean)", path)
	}
	var fd int
	if dir {
		fd, err = openNoFollow(path)
	} else {
		var parent int
		if parent, err = openNoFollow(filepath.Dir(path)); err == nil {
			fd, err = unix.Openat(parent, filepath.Base(path), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
			unix.Close(parent)
		}
	}
	if err != nil {
		return 0, 0, fmt.Errorf("%s: refused (not the expected kind, a symbolic link in the path, or inaccessible)", path)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, 0, fmt.Errorf("%s: cannot be inspected", path)
	}
	if kind := st.Mode & unix.S_IFMT; (dir && kind != unix.S_IFDIR) || (!dir && kind != unix.S_IFREG) {
		return 0, 0, fmt.Errorf("%s: refused (not the expected kind)", path)
	}
	if st.Uid != uint32(uid) {
		return 0, 0, fmt.Errorf("%s: not yours (owned by uid %d); ask its owner", path, st.Uid)
	}
	before = fs.FileMode(st.Mode & 0o777)
	if fixHook != nil {
		fixHook()
	}
	if err := unix.Fchmod(fd, uint32(st.Mode)&0o7777&^0o077); err != nil {
		return before, before, fmt.Errorf("%s: chmod failed: %v", path, err)
	}
	if err := unix.Fstat(fd, &st); err != nil {
		return before, before, fmt.Errorf("%s: cannot be re-inspected", path)
	}
	return before, fs.FileMode(st.Mode & 0o777), nil
}

// openNoFollow opens an absolute directory path one component at a time with openat(O_NOFOLLOW|O_DIRECTORY) from the root, so no component,
// ancestor or leaf, can be a symbolic link (R950-FIX-1, A F4 / C P3-3).
func openNoFollow(path string) (int, error) {
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, name := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if name == "" {
			continue
		}
		next, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

func unixMode(m uint32) fs.FileMode {
	mode := fs.FileMode(m&0o777) | fs.ModeDir
	if m&unix.S_ISUID != 0 {
		mode |= fs.ModeSetuid
	}
	if m&unix.S_ISGID != 0 {
		mode |= fs.ModeSetgid
	}
	if m&unix.S_ISVTX != 0 {
		mode |= fs.ModeSticky
	}
	return mode
}
