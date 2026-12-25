//go:build linux

package docker

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// CONTAINER-UID, item 4: a tree the Bridge wrote (git's 0644, 0444 and 0755) becomes writable for the container's user whatever the modes were.
func TestGrantTreeMakesTheBridgesOwnFilesWritableForTheContainersUser(t *testing.T) {
	root := aclDir(t)
	me := uint32(os.Geteuid())
	cont := uint32(437680)
	fs := OSFS()
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fs.SetACL(work, true, WorkDefaultACL(me, cont)); err != nil {
		aclSkip(t, "this process cannot set a list here: %v", err)
	}
	mk := func(rel string, mode os.FileMode, dir bool) string {
		p := filepath.Join(work, rel)
		var err error
		if dir {
			err = os.MkdirAll(p, 0o755)
		} else {
			err = os.WriteFile(p, []byte("x"), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	d := mk("repo", 0o755, true)
	sub := mk("repo/src", 0o755, true)
	f1 := mk("repo/src/a.go", 0o644, false)
	f2 := mk("repo/readme", 0o444, false)
	f3 := mk("repo/run.sh", 0o755, false)
	link := filepath.Join(work, "repo", "ln")
	outside := filepath.Join(root, "outside")
	if err := os.WriteFile(outside, []byte("o"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	// the mask of git's 0644 under the default list is r--: the container's user cannot write
	if i, _ := fs.Lstat(f1); hasWrite(i.Access, cont) {
		t.Fatalf("precondition: %+v", i.Access)
	}
	n, err := GrantTree(work, me, cont, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n != 6 { // work, repo, src, a.go, readme, run.sh (the link is not counted)
		t.Errorf("changed %d entries, want 6", n)
	}
	for _, p := range []string{work, d, sub} {
		i, _ := fs.Lstat(p)
		if !i.Access.Equal(WorkDefaultACL(me, cont)) || !i.Default.Equal(WorkDefaultACL(me, cont)) || i.Mode.Perm() != 0o770 {
			t.Errorf("%s: %+v mode %o", p, i, i.Mode.Perm())
		}
	}
	for p, x := range map[string]bool{f1: false, f2: false, f3: true} {
		i, _ := fs.Lstat(p)
		perm := PermR | PermW
		if x {
			perm |= PermX
		}
		want := ACL{{ACLUserObj, perm, 0}, {ACLUser, perm, me}, {ACLUser, perm, cont}, {ACLGroupObj, 0, 0}, {ACLMask, perm, 0}, {ACLOther, 0, 0}}
		if !i.Access.Equal(want) || len(i.Default) != 0 {
			t.Errorf("%s: %+v", p, i)
		}
		if i.Mode.Perm()&0o070 != uint32ToMode(perm)<<3 {
			t.Errorf("%s: the mode's group bits (the mask) are %o", p, i.Mode.Perm())
		}
	}
	// the link and what it points to were not touched
	if i, _ := fs.Lstat(outside); len(i.Access) != 0 || i.Mode.Perm() != 0o644 {
		t.Errorf("the target of a link was changed: %+v", i)
	}
	if i, _ := fs.Lstat(link); len(i.Access) != 0 {
		t.Errorf("a link has a list: %+v", i)
	}
	for _, p := range []string{f1, f2, f3} {
		if i, _ := fs.Lstat(p); !hasWrite(i.Access, cont) || !hasWrite(i.Access, me) {
			t.Errorf("%s: the container's user or the Bridge cannot write it", p)
		}
	}
}

func uint32ToMode(p uint16) os.FileMode { return os.FileMode(p) }

// hasWrite is the kernel's rule: a named entry allows what the entry AND the mask allow.
func hasWrite(a ACL, id uint32) bool {
	mask := uint16(PermR | PermW | PermX)
	for _, e := range a {
		if e.Tag == ACLMask {
			mask = e.Perm
		}
	}
	for _, e := range a {
		if e.Tag == ACLUser && e.ID == id && e.Perm&mask&PermW != 0 {
			return true
		}
	}
	return false
}

func TestGrantTreeLeavesWhatIsNotTheBridgesAndRefusesBadInput(t *testing.T) {
	if _, err := GrantTree("relative", 1000, 437680, 0); err == nil {
		t.Error("a relative root")
	}
	if _, err := GrantTree("/a/../b", 1000, 437680, 0); err == nil {
		t.Error("an unclean root")
	}
	for _, c := range []uint32{0, 1000} {
		if _, err := GrantTree("/a", 1000, c, 0); err == nil {
			t.Errorf("container uid %d", c)
		}
	}
	root := aclDir(t)
	for i := 0; i < 5; i++ {
		if err := os.WriteFile(filepath.Join(root, string(rune('a'+i))), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := GrantTree(root, uint32(os.Geteuid()), 437680, 3); err != ErrGrantTooMany {
		t.Errorf("a tree past the bound: %v", err)
	}
}

func TestGrantTreeSkipsAnEntryOfAnotherOwner(t *testing.T) {
	root := aclDir(t)
	p := filepath.Join(root, "theirs")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// the owner is checked against the Bridge's uid given: another uid than the file's owner leaves it alone
	n, err := GrantTree(root, uint32(os.Geteuid())+1, 437680, 0)
	if err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
	if i, _ := OSFS().Lstat(p); len(i.Access) != 0 {
		t.Errorf("%+v", i)
	}
}

// The kernel fact the wrapper's repair rests on (wsrun/repair_linux.go): a file made with an explicit 0600 under a directory with a default list has an EMPTY mask, so the Bridge's named
// entry allows nothing; adding the group read bit (what the repair does) is setting the mask to r--, and the Bridge can read it.
func TestAnExplicit0600FileHasAnEmptyMaskAndTheGroupReadBitRestoresReadForTheBridge(t *testing.T) {
	root := aclDir(t)
	me := uint32(os.Geteuid())
	fs := OSFS()
	work := filepath.Join(root, "claude")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fs.SetACL(work, true, WorkDefaultACL(me, 437680)); err != nil {
		aclSkip(t, "this process cannot set a list here: %v", err)
	}
	f := filepath.Join(work, "s.jsonl")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	i, _ := fs.Lstat(f)
	var mask uint16 = 0xFF
	for _, e := range i.Access {
		if e.Tag == ACLMask {
			mask = e.Perm
		}
	}
	if mask != 0 {
		t.Fatalf("a 0600 file under the default list has mask %o, want 0", mask)
	}
	if err := os.Chmod(f, 0o640); err != nil {
		t.Fatal(err)
	}
	i, _ = fs.Lstat(f)
	for _, e := range i.Access {
		if e.Tag == ACLMask {
			mask = e.Perm
		}
	}
	if mask != PermR {
		t.Fatalf("after the group read bit the mask is %o, want r--", mask)
	}
	for _, e := range i.Access {
		if e.Tag == ACLUser && e.ID == me && e.Perm&mask != PermR {
			t.Errorf("the Bridge's effective right is %o, want r--", e.Perm&mask)
		}
	}
}

// Review #1772 P2-1 (task #1777): a directory above the file, swapped for a link to the Bridge's own files while the walk runs, is never followed: the descriptor of the directory the
// walk holds still names the old one, and a link looked up is refused. The seam is called after a name was listed and before it is looked up, which is where the container's user acts.
func TestGrantTreeNeverFollowsADirectoryAboveTheFileThatWasSwappedForALink(t *testing.T) {
	root := aclDir(t)
	me := uint32(os.Geteuid())
	cont := uint32(437680)
	fs := OSFS()
	work := filepath.Join(root, "id", "work")
	if err := os.MkdirAll(filepath.Join(work, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(root, "id", "opencode.password") // the Bridge's own file OUTSIDE work/
	if err := os.WriteFile(secret, []byte("pw"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "a", "opencode.password"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fs.SetACL(work, false, WorkDefaultACL(me, cont)); err != nil {
		aclSkip(t, "this process cannot set a list here: %v", err)
	}
	swapped := false
	grantBefore = func(rel string) {
		if rel == "a" && !swapped {
			swapped = true
			if err := os.Rename(filepath.Join(work, "a"), filepath.Join(work, "a.old")); err != nil {
				t.Error(err)
				return
			}
			if err := os.Symlink(filepath.Join(root, "id"), filepath.Join(work, "a")); err != nil {
				t.Error(err)
			}
		}
	}
	defer func() { grantBefore = nil }()
	_, err := GrantTree(work, me, cont, 0)
	_ = err // a swap may be seen (an error) or not seen (the old directory is walked): both are acceptable; a grant through the link is not
	if !swapped {
		t.Fatal("the seam did not run")
	}
	if i, e := fs.Lstat(secret); e != nil || len(i.Access) != 0 {
		t.Fatalf("the Bridge's file outside work/ was granted through a link: %+v %v", i, e)
	}
	if i, e := fs.Lstat(filepath.Join(root, "id")); e != nil || hasWrite(i.Access, cont) {
		t.Fatalf("the directory above work/ was granted: %+v", i)
	}
}

// The same swap one level deeper: the directory the walk already holds is swapped, then its file is looked up.
func TestGrantTreeHoldsTheDirectoryItWalksNotItsName(t *testing.T) {
	root := aclDir(t)
	me := uint32(os.Geteuid())
	cont := uint32(437680)
	fs := OSFS()
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(filepath.Join(work, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "f")
	if err := os.WriteFile(target, []byte("o"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "a", "b", "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fs.SetACL(work, false, WorkDefaultACL(me, cont)); err != nil {
		aclSkip(t, "this process cannot set a list here: %v", err)
	}
	done := false
	grantBefore = func(rel string) {
		if rel == filepath.Join("a", "b", "f") && !done { // the walk holds a/b: replace the NAME a/b by a link to outside
			done = true
			_ = os.Rename(filepath.Join(work, "a", "b"), filepath.Join(work, "a", "b.old"))
			_ = os.Symlink(outside, filepath.Join(work, "a", "b"))
		}
	}
	defer func() { grantBefore = nil }()
	_, _ = GrantTree(work, me, cont, 0)
	if !done {
		t.Fatal("the seam did not run")
	}
	if i, e := fs.Lstat(target); e != nil || len(i.Access) != 0 {
		t.Fatalf("a file outside the tree was granted through a swapped name: %+v", i)
	}
}

// A file replaced by another file between its lookup and its opening is not the file that was looked up: the walk stops and the other file is not granted.
func TestGrantTreeRefusesAFileReplacedBetweenItsLookupAndItsOpening(t *testing.T) {
	root := aclDir(t)
	me := uint32(os.Geteuid())
	cont := uint32(437680)
	fs := OSFS()
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fs.SetACL(work, true, WorkDefaultACL(me, cont)); err != nil {
		aclSkip(t, "this process cannot set a list here: %v", err)
	}
	other := filepath.Join(root, "other")
	if err := os.WriteFile(other, []byte("o"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	grantAfterLookup = func(rel string) {
		if rel == "f" {
			_ = os.Remove(filepath.Join(work, "f"))
			_ = os.Link(other, filepath.Join(work, "f")) // another regular file under the same name
		}
	}
	defer func() { grantAfterLookup = nil }()
	if _, err := GrantTree(work, me, cont, 0); !errors.Is(err, ErrGrantSwapped) {
		t.Errorf("a replaced file: %v", err)
	}
	if i, _ := fs.Lstat(other); len(i.Access) != 0 {
		t.Errorf("the file put in its place was granted: %+v", i)
	}
}

// WP2 (ADR-022 A1 section 5): a regular file with more than one link shares its inode with another name, so a list set on it would land on the other name too (the Bridge's own clone, when
// a seed shared objects by link). GrantTree refuses such a file and does not change it.
func TestGrantTreeRefusesAFileWithMoreThanOneLinkAndDoesNotChangeIt(t *testing.T) {
	root := aclDir(t)
	me := uint32(os.Geteuid())
	cont := uint32(437680)
	fs := OSFS()
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fs.SetACL(work, true, WorkDefaultACL(me, cont)); err != nil {
		aclSkip(t, "this process cannot set a list here: %v", err)
	}
	outside := filepath.Join(root, "bridge-clone-object")
	if err := os.WriteFile(outside, []byte("o"), 0o444); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(work, "obj")
	if err := os.Link(outside, inside); err != nil {
		t.Fatal(err)
	}
	_, err := GrantTree(work, me, cont, 0)
	if !errors.Is(err, ErrGrantLinked) {
		t.Fatalf("a file with two links was not refused: %v", err)
	}
	for _, p := range []string{outside, inside} {
		if i, e := fs.Lstat(p); e != nil || hasWrite(i.Access, cont) || len(i.Access) != 0 {
			t.Fatalf("%s was changed: %+v %v", p, i.Access, e)
		}
	}
}
