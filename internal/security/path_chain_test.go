//go:build unix

package security

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ADR-032 S1 (item 3, D54): the per-component private path chain. Ownership is presented through the Owner hook, so the tests run
// the same as root and as an ordinary user.

func mkdirMode(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// chainHome builds <tmp>/home (0755) / .local (0775) / .local/state (0775) / .local/state/cirak (0700).
func chainHome(t *testing.T) (home, leaf string) {
	t.Helper()
	base := t.TempDir()
	home = filepath.Join(base, "home")
	mkdirMode(t, home, 0o755)
	mkdirMode(t, filepath.Join(home, ".local"), 0o775)
	mkdirMode(t, filepath.Join(home, ".local", "state"), 0o775)
	leaf = filepath.Join(home, ".local", "state", "cirak")
	mkdirMode(t, leaf, 0o700)
	return home, leaf
}

const me = 4242

// ownerAs reports every path as owned by me, except the listed paths with their given owner.
func ownerAs(over map[string]uint32) func(string, fs.FileInfo) (uint32, bool) {
	return func(p string, _ fs.FileInfo) (uint32, bool) {
		if o, ok := over[p]; ok {
			return o, true
		}
		return me, true
	}
}

func paths(issues []ChainIssue) []string {
	var out []string
	for _, i := range issues {
		out = append(out, i.Path+"="+i.Kind)
	}
	return out
}

// ancestorsOf returns the components above base, which belong to the test runner's temp directory: they are presented as root-owned.
func systemOwners(base string, extra map[string]uint32) map[string]uint32 {
	m := map[string]uint32{}
	for p := filepath.Dir(base); ; p = filepath.Dir(p) {
		m[p] = 0
		if p == "/" {
			break
		}
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestChainNamesExactlyTheWritableAncestorsNotTheLeaf(t *testing.T) {
	home, leaf := chainHome(t)
	issues, exists, err := CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(home, nil))})
	if err != nil || !exists {
		t.Fatalf("err %v exists %v", err, exists)
	}
	want := []string{filepath.Join(home, ".local") + "=" + ChainWritable, filepath.Join(home, ".local", "state") + "=" + ChainWritable}
	if strings.Join(paths(issues), "|") != strings.Join(want, "|") {
		t.Fatalf("issues %v, want %v", paths(issues), want)
	}
	for _, i := range issues {
		if !i.Fixable || i.Mode.Perm() != 0o775 {
			t.Errorf("an owned group-writable component must be fixable with its mode: %+v", i)
		}
	}
}

func TestChainRootOwnedAncestor(t *testing.T) {
	home, leaf := chainHome(t)
	local := filepath.Join(home, ".local")
	// a root-owned 0755 ancestor is trusted (root can change any path anyway): not named
	if err := os.Chmod(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(local, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	issues, _, _ := CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(home, map[string]uint32{local: 0}))})
	if len(issues) != 0 {
		t.Fatalf("a root-owned 0755 ancestor is not an issue: %v", paths(issues))
	}
	// a root-owned group-writable ancestor is named and never offered: not yours
	if err := os.Chmod(local, 0o775); err != nil {
		t.Fatal(err)
	}
	issues, _, _ = CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(home, map[string]uint32{local: 0}))})
	if len(issues) != 1 || issues[0].Path != local || issues[0].Kind != ChainWritable || issues[0].Fixable || issues[0].Owner != 0 {
		t.Fatalf("root-owned 0775: %+v", issues)
	}
}

func TestChainForeignOwnerIsNamedNeverOffered(t *testing.T) {
	home, leaf := chainHome(t)
	local := filepath.Join(home, ".local")
	if err := os.Chmod(local, 0o755); err != nil {
		t.Fatal(err)
	}
	issues, _, _ := CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(home, map[string]uint32{local: 777}))})
	var got []ChainIssue
	for _, i := range issues {
		if i.Path == local {
			got = append(got, i)
		}
	}
	if len(got) != 1 || got[0].Kind != ChainNotOwned || got[0].Fixable || got[0].Owner != 777 {
		t.Fatalf("foreign owner: %+v", issues)
	}
}

func TestChainRefusesASymlinkedComponentAndDoesNotFollowIt(t *testing.T) {
	home, _ := chainHome(t)
	elsewhere := filepath.Join(filepath.Dir(home), "elsewhere")
	mkdirMode(t, elsewhere, 0o777) // would be an issue if the walk followed the link
	mkdirMode(t, filepath.Join(elsewhere, "cirak"), 0o700)
	link := filepath.Join(home, "link")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}
	issues, _, _ := CheckPrivateChain(filepath.Join(link, "cirak"), me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(home, nil))})
	if len(issues) != 1 || issues[0].Path != link || issues[0].Kind != ChainSymlink || issues[0].Fixable {
		t.Fatalf("symlink: %v", paths(issues))
	}
}

func TestChainSkipsAStickyRootOwnedComponent(t *testing.T) {
	base := t.TempDir()
	tmp := filepath.Join(base, "tmp")
	mkdirMode(t, tmp, 0o777|fs.ModeSticky)
	if err := os.Chmod(tmp, 0o777|fs.ModeSticky); err != nil {
		t.Fatal(err)
	}
	leaf := filepath.Join(tmp, "cirak")
	mkdirMode(t, leaf, 0o700)
	issues, _, _ := CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(base, map[string]uint32{base: 0, tmp: 0}))})
	if len(issues) != 0 {
		t.Fatalf("a sticky root-owned component is skipped: %v", paths(issues))
	}
	// sticky but owned by somebody else is not the /tmp exemption
	issues, _, _ = CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(base, map[string]uint32{base: 0}))})
	if len(issues) != 1 || issues[0].Path != tmp || issues[0].Kind != ChainWritable {
		t.Fatalf("a sticky component of the user is still flagged: %v", paths(issues))
	}
}

func TestChainFlagsASingleMemberPrivateGroupWithTheHarmlessNote(t *testing.T) {
	home, leaf := chainHome(t)
	issues, _, _ := CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(home, nil)), PrivateGroup: func(string, fs.FileInfo) bool { return true }})
	if len(issues) != 2 {
		t.Fatalf("a private-group 0775 is still flagged: %v", paths(issues))
	}
	for _, i := range issues {
		if !i.Fixable || !strings.Contains(i.Note, "private group") {
			t.Errorf("missing the private-group note: %+v", i)
		}
	}
	// other-writable is never softened by the note
	if err := os.Chmod(filepath.Join(home, ".local"), 0o777); err != nil {
		t.Fatal(err)
	}
	issues, _, _ = CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(home, nil)), PrivateGroup: func(string, fs.FileInfo) bool { return true }})
	if issues[0].Note != "" {
		t.Errorf("an other-writable component carries the harmless note: %+v", issues[0])
	}
}

func TestChainLeafRules(t *testing.T) {
	home, leaf := chainHome(t)
	for _, p := range []string{filepath.Join(home, ".local"), filepath.Join(home, ".local", "state")} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	owners := systemOwners(home, nil)
	if err := os.Chmod(leaf, 0o750); err != nil {
		t.Fatal(err)
	}
	issues, _, _ := CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	if len(issues) != 1 || issues[0].Kind != ChainLeafMode || issues[0].Path != leaf {
		t.Fatalf("leaf 0750: %v", paths(issues))
	}
	if issues, _, _ = CheckPrivateChain(leaf, me, ChainOptions{Owner: ownerAs(owners)}); len(issues) != 0 {
		t.Fatalf("without PrivateLeaf the leaf mode is the caller's: %v", paths(issues))
	}
	missing := filepath.Join(leaf, "nope")
	if _, exists, err := CheckPrivateChain(missing, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)}); exists || err != nil {
		t.Fatalf("a missing leaf: exists %v err %v", exists, err)
	}
	if _, _, err := CheckPrivateChain("relative/path", me, ChainOptions{}); err == nil {
		t.Fatal("a relative path is accepted")
	}
	file := filepath.Join(home, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if issues, _, _ = CheckPrivateChain(filepath.Join(file, "x"), me, ChainOptions{Owner: ownerAs(owners)}); len(issues) != 1 || issues[0].Kind != ChainNotDir {
		t.Fatalf("a file component: %v", paths(issues))
	}
}

func TestChainErrorNamesTheComponentsAndTheFixCommand(t *testing.T) {
	home, leaf := chainHome(t)
	issues, _, _ := CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(home, nil))})
	msg := (&ChainError{Issues: issues}).Error()
	for _, want := range []string{filepath.Join(home, ".local") + " ", filepath.Join(home, ".local", "state") + " ", "group- or other-writable", "cirak doctor --fix"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q lacks %q", msg, want)
		}
	}
}

func modeOf(t *testing.T, p string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode()
}

func TestFixGoWRemovesOnlyGroupAndOtherWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	mkdirMode(t, dir, 0o777)
	if err := os.Chmod(dir, 0o777|fs.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	before, after, err := FixGoW(dir, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, dir); got.Perm() != 0o755 || got&fs.ModeSetgid == 0 {
		t.Fatalf("mode after go-w %v (want 0755 with setgid kept, never 0700)", got)
	}
	if before.Perm() != 0o777 || after.Perm() != 0o755 {
		t.Fatalf("reported %v -> %v", before, after)
	}
}

func TestFixGoWRefusesASymlinkAndAForeignOwner(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	mkdirMode(t, target, 0o777)
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FixGoW(link, os.Geteuid()); err == nil {
		t.Fatal("a symlink was followed")
	}
	if modeOf(t, target).Perm() != 0o777 {
		t.Fatal("the symlink target was changed")
	}
	if _, _, err := FixGoW(target, os.Geteuid()+1); err == nil {
		t.Fatal("a component of another owner was changed")
	}
	if modeOf(t, target).Perm() != 0o777 {
		t.Fatal("the foreign component was changed")
	}
}

// The check and the change act on one descriptor: a component swapped for a symlink after the check is never followed by the chmod.
func TestFixGoWChangesTheDescriptorItCheckedNotThePath(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "d")
	mkdirMode(t, dir, 0o775)
	victim := filepath.Join(base, "victim")
	mkdirMode(t, victim, 0o777)
	moved := filepath.Join(base, "moved")
	fixHook = func() {
		if err := os.Rename(dir, moved); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(victim, dir); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { fixHook = nil })
	if _, _, err := FixGoW(dir, os.Geteuid()); err != nil {
		t.Fatal(err)
	}
	if modeOf(t, victim).Perm() != 0o777 {
		t.Fatal("the chmod followed a symlink swapped in after the check")
	}
	if modeOf(t, moved).Perm() != 0o755 {
		t.Fatalf("the checked directory was not changed: %v", modeOf(t, moved))
	}
}

var _ = syscall.Getuid

// R950-FIX-1 (A F1/F2, C P3-1): the one exception to "never follow a symlink" (a root-owned link in a clean root-owned parent) and its
// target chain, checked hop by hop.

// linkTree builds <base>/sys (root-owned, 0755) holding the root-owned link "rl" -> target, and returns base, the link and the owners map.
func linkTree(t *testing.T, target string) (base, link string, owners map[string]uint32) {
	t.Helper()
	base = t.TempDir()
	sys := filepath.Join(base, "sys")
	mkdirMode(t, sys, 0o755)
	link = filepath.Join(sys, "rl")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	owners = systemOwners(base, map[string]uint32{base: 0, sys: 0, link: 0})
	return base, link, owners
}

func kinds(issues []ChainIssue) map[string]string {
	m := map[string]string{}
	for _, i := range issues {
		m[i.Path] = i.Kind
	}
	return m
}

func TestChainRootLinkToACleanTreeIsAccepted(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "dest")
	mkdirMode(t, dest, 0o755)
	mkdirMode(t, filepath.Join(dest, "leaf"), 0o700)
	_, link, owners := linkTree(t, dest)
	owners = systemOwners(filepath.Dir(dest), owners)
	issues, exists, err := CheckPrivateChain(filepath.Join(link, "leaf"), me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	if err != nil || !exists || len(issues) != 0 {
		t.Fatalf("a root-owned link in a clean root-owned parent to a clean tree: %v exists %v err %v", paths(issues), exists, err)
	}
}

func TestChainRootLinkIntoAGroupWritableTreeNamesTheTarget(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "dest")
	mkdirMode(t, dest, 0o775)
	mkdirMode(t, filepath.Join(dest, "leaf"), 0o700)
	_, link, owners := linkTree(t, dest)
	owners = systemOwners(filepath.Dir(dest), owners)
	issues, _, _ := CheckPrivateChain(filepath.Join(link, "leaf"), me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	if kinds(issues)[dest] != ChainWritable {
		t.Fatalf("the followed target chain is not re-checked: %v", paths(issues))
	}
}

func TestChainRootLinkInAGroupWritableParentIsRefusedUnfollowed(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "dest")
	mkdirMode(t, dest, 0o777) // would be named if the link were followed
	mkdirMode(t, filepath.Join(dest, "leaf"), 0o700)
	base, link, owners := linkTree(t, dest)
	chmodSecurity(t, filepath.Join(base, "sys"), 0o775)
	issues, _, _ := CheckPrivateChain(filepath.Join(link, "leaf"), me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	k := kinds(issues)
	if k[link] != ChainSymlink || k[filepath.Join(base, "sys")] != ChainWritable {
		t.Fatalf("a root link in an unclean parent: %v", paths(issues))
	}
	if _, followed := k[dest]; followed {
		t.Fatalf("the link in an unclean parent was followed: %v", paths(issues))
	}
}

// A F2 probe T6b: a root-owned link whose target path holds a world-writable root directory and a link owned by another user. Resolving
// the whole target at once hid both; hop by hop names them.
func TestChainRootLinkTargetIsCheckedHopByHop(t *testing.T) {
	w := t.TempDir()
	w6 := filepath.Join(w, "w6")
	mkdirMode(t, w6, 0o777)
	dest := filepath.Join(w, "dest6")
	mkdirMode(t, dest, 0o700)
	mkdirMode(t, filepath.Join(dest, "leaf"), 0o700)
	hop := filepath.Join(w6, "hop")
	if err := os.Symlink(dest, hop); err != nil {
		t.Fatal(err)
	}
	_, link, owners := linkTree(t, hop)
	owners = systemOwners(w, owners)
	owners[w], owners[w6], owners[hop] = 0, 0, 1234
	issues, _, _ := CheckPrivateChain(filepath.Join(link, "leaf"), me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	k := kinds(issues)
	if k[w6] != ChainWritable || k[hop] != ChainSymlink {
		t.Fatalf("T6b: the nested hop is not named: %v", paths(issues))
	}
	for _, i := range issues {
		if strings.HasPrefix(i.Path, dest) {
			t.Fatalf("T6b: a link owned by another user was followed: %v", paths(issues))
		}
	}
}

// T6c, the control: a root-owned link to a clean root-owned directory holding a second root-owned link to a clean tree is accepted.
func TestChainNestedCleanRootLinksAreAccepted(t *testing.T) {
	w := t.TempDir()
	mid := filepath.Join(w, "mid")
	mkdirMode(t, mid, 0o755)
	dest := filepath.Join(w, "dest")
	mkdirMode(t, dest, 0o755)
	mkdirMode(t, filepath.Join(dest, "leaf"), 0o700)
	hop := filepath.Join(mid, "hop")
	if err := os.Symlink(dest, hop); err != nil {
		t.Fatal(err)
	}
	_, link, owners := linkTree(t, hop)
	owners = systemOwners(w, owners)
	owners[w], owners[mid], owners[hop] = 0, 0, 0
	issues, exists, _ := CheckPrivateChain(filepath.Join(link, "leaf"), me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	if len(issues) != 0 || !exists {
		t.Fatalf("T6c: clean nested root links: %v", paths(issues))
	}
}

func TestChainUninspectableComponentIsExactlyOneIssue(t *testing.T) {
	home, leaf := chainHome(t)
	for _, p := range []string{filepath.Join(home, ".local"), filepath.Join(home, ".local", "state")} {
		chmodSecurity(t, p, 0o755)
	}
	denied := filepath.Join(home, ".local")
	lstat := func(p string) (fs.FileInfo, error) {
		if p == denied {
			return nil, &fs.PathError{Op: "lstat", Path: p, Err: syscall.EACCES}
		}
		return os.Lstat(p)
	}
	issues, exists, err := CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(systemOwners(home, nil)), Lstat: lstat})
	if err != nil || !exists || len(issues) != 1 || issues[0].Path != denied || issues[0].Kind != ChainUninspect || issues[0].Fixable {
		t.Fatalf("an uninspectable component: %+v exists %v err %v", issues, exists, err)
	}
}

// A F4 / C P3-3: FixGoW resolves the path component by component without following a symlinked ancestor.
func TestFixGoWRefusesASymlinkedAncestor(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	mkdirMode(t, real, 0o755)
	mkdirMode(t, filepath.Join(real, "b"), 0o777)
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FixGoW(filepath.Join(link, "b"), os.Geteuid()); err == nil {
		t.Fatal("FixGoW followed a symlinked ancestor")
	}
	if modeOf(t, filepath.Join(real, "b")).Perm() != 0o777 {
		t.Fatal("the directory behind a symlinked ancestor was changed")
	}
	if _, _, err := FixGoW("relative/b", os.Geteuid()); err == nil {
		t.Fatal("a relative path was accepted")
	}
}

func chmodSecurity(t *testing.T, p string, m fs.FileMode) {
	t.Helper()
	if err := os.Chmod(p, m); err != nil {
		t.Fatal(err)
	}
}

// R950-FIX-2 (A #957 N1): a ".." in a root-owned link's text is applied to the RESOLVED directory, as the kernel does, never collapsed lexically.
// Shape: root link s/rl -> <T>/t/hop/../dest, t root-owned 0755, t/hop a link owned by uid 1234 -> <T>/w/evil, w root-owned 0777. The kernel
// resolves hop first and goes up from its target (w), so hop must be inspected (and refused); the lexical form <T>/t/dest is clean and hid it.
func TestChainDotDotAfterALinkInARootLinkIsResolvedNotCollapsed(t *testing.T) {
	T := t.TempDir()
	tdir := filepath.Join(T, "t")
	mkdirMode(t, tdir, 0o755)
	mkdirMode(t, filepath.Join(tdir, "dest"), 0o700) // the lexical decoy: clean
	w := filepath.Join(T, "w")
	mkdirMode(t, w, 0o777)
	mkdirMode(t, filepath.Join(w, "evil"), 0o755)
	mkdirMode(t, filepath.Join(w, "dest"), 0o700) // where the kernel really lands
	hop := filepath.Join(tdir, "hop")
	if err := os.Symlink(filepath.Join(w, "evil"), hop); err != nil {
		t.Fatal(err)
	}
	_, link, owners := linkTree(t, tdir+"/hop/../dest") // the raw text: filepath.Join would collapse it
	owners = systemOwners(T, owners)
	owners[T], owners[tdir], owners[w], owners[hop] = 0, 0, 0, 1234
	issues, ex, err := CheckPrivateChain(link, me, ChainOptions{Owner: ownerAs(owners)})
	_, _ = ex, err
	if kinds(issues)[hop] != ChainSymlink {
		t.Fatalf("N1: the link before the .. was not inspected: %v", paths(issues))
	}
}

// The control: a ".." after a real directory (no link before it) is still accepted.
func TestChainCleanDotDotInARootLinkIsAccepted(t *testing.T) {
	T := t.TempDir()
	a := filepath.Join(T, "a")
	mkdirMode(t, a, 0o755)
	dest := filepath.Join(T, "dest")
	mkdirMode(t, dest, 0o755)
	mkdirMode(t, filepath.Join(dest, "leaf"), 0o700)
	_, link, owners := linkTree(t, a+"/../dest") // the raw text
	owners = systemOwners(T, owners)
	owners[T], owners[a] = 0, 0
	issues, exists, _ := CheckPrivateChain(filepath.Join(link, "leaf"), me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	if len(issues) != 0 || !exists {
		t.Fatalf("a clean .. was refused: %v exists %v", paths(issues), exists)
	}
}

// A #957 R7: a RELATIVE target is resolved against the link's own directory, not the root.
func TestChainRelativeRootLinkTargetIsResolvedFromTheLinkDirectory(t *testing.T) {
	base := t.TempDir()
	sys := filepath.Join(base, "sys")
	mkdirMode(t, sys, 0o755)
	mkdirMode(t, filepath.Join(sys, "dest"), 0o775) // group-writable: must be named when reached through the relative link
	mkdirMode(t, filepath.Join(sys, "dest", "leaf"), 0o700)
	link := filepath.Join(sys, "rl")
	if err := os.Symlink("dest", link); err != nil {
		t.Fatal(err)
	}
	owners := systemOwners(base, map[string]uint32{base: 0, sys: 0, link: 0})
	issues, exists, _ := CheckPrivateChain(filepath.Join(link, "leaf"), me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	if !exists || kinds(issues)[filepath.Join(sys, "dest")] != ChainWritable {
		t.Fatalf("a relative root link target: %v exists %v", paths(issues), exists)
	}
}

// A #957 R6: a link loop and a chain longer than the cap end with a symlink issue (no hang, no silent pass).
func TestChainRootLinkLoopsAndLongChainsStopAtTheCap(t *testing.T) {
	base := t.TempDir()
	sys := filepath.Join(base, "sys")
	mkdirMode(t, sys, 0o755)
	loop := filepath.Join(sys, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	owners := systemOwners(base, map[string]uint32{base: 0, sys: 0, loop: 0})
	links := []string{}
	for i := 0; i < maxChainLinks+2; i++ {
		links = append(links, filepath.Join(sys, fmt.Sprintf("l%02d", i)))
	}
	dest := filepath.Join(sys, "dest")
	mkdirMode(t, dest, 0o700)
	for i, l := range links {
		next := dest
		if i+1 < len(links) {
			next = links[i+1]
		}
		if err := os.Symlink(next, l); err != nil {
			t.Fatal(err)
		}
		owners[l] = 0
	}
	for name, p := range map[string]string{"self-loop": loop, "chain over the cap": links[0]} {
		done := make(chan []ChainIssue, 1)
		go func(p string) {
			issues, _, _ := CheckPrivateChain(p, me, ChainOptions{Owner: ownerAs(owners)})
			done <- issues
		}(p)
		var issues []ChainIssue
		select {
		case issues = <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the walk did not terminate (the link cap is gone)", name)
		}
		found := false
		for _, i := range issues {
			found = found || i.Kind == ChainSymlink
		}
		if !found {
			t.Errorf("%s: no symlink issue at the cap: %v", name, paths(issues))
		}
	}
}

// A #957 R5: a relative or unclean path is refused before anything is opened, even when the same text exists below "/".
func TestFixGoWRefusesARelativeOrUncleanPathThatWouldResolveFromRoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	mkdirMode(t, dir, 0o777)
	for _, p := range []string{strings.TrimPrefix(dir, "/"), dir + "/.", filepath.Dir(dir) + "//d"} {
		if _, _, err := FixGoW(p, os.Geteuid()); err == nil {
			t.Errorf("FixGoW(%q) was accepted", p)
		}
	}
	if modeOf(t, dir).Perm() != 0o777 {
		t.Fatal("a refused path still changed the directory")
	}
}

// R950-FIX-3 (A #966 finding 2): the leaf rules apply to the final resolved directory even when a root link's text ends in "." or "..".
func TestChainLeafRulesApplyAfterATrailingDotOrDotDotInARootLink(t *testing.T) {
	T := t.TempDir()
	o := filepath.Join(T, "o755")
	mkdirMode(t, o, 0o755) // not a private leaf
	mkdirMode(t, filepath.Join(o, "sub"), 0o700)
	for _, text := range []string{o + "/.", o + "/sub/.."} {
		_, link, owners := linkTree(t, text)
		owners = systemOwners(T, owners)
		owners[T] = 0
		issues, _, _ := CheckPrivateChain(link, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
		if kinds(issues)[o] != ChainLeafMode {
			t.Errorf("link -> %q: the leaf rule was skipped: %v", text, paths(issues))
		}
	}
	// a trailing ".." onto a directory that is not ours: not_owned and leaf_mode, as the direct path gives
	_, link, owners := linkTree(t, o+"/sub/..")
	owners = systemOwners(T, owners)
	owners[T], owners[o] = 0, 777
	issues, _, _ := CheckPrivateChain(link, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	if kinds(issues)[o] == "" {
		t.Errorf("a foreign leaf reached through a trailing .. is not named: %v", paths(issues))
	}
}

// R950-FIX-3 (A #966 finding 3): the root component itself is checked.
func TestChainChecksTheRootComponent(t *testing.T) {
	home, leaf := chainHome(t)
	owners := systemOwners(home, nil)
	owners["/"] = 777 // "/" presented as another account's directory
	issues, _, _ := CheckPrivateChain(leaf, me, ChainOptions{PrivateLeaf: true, Owner: ownerAs(owners)})
	if kinds(issues)["/"] != ChainNotOwned {
		t.Fatalf("an unsafe / is not named: %v", paths(issues))
	}
}

// The link cap is pinned with its own deadline: a walk that does not terminate fails here instead of hanging the package.
func TestChainSelfLoopTerminatesWithinADeadline(t *testing.T) {
	base := t.TempDir()
	sys := filepath.Join(base, "sys")
	mkdirMode(t, sys, 0o755)
	loop := filepath.Join(sys, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	owners := systemOwners(base, map[string]uint32{base: 0, sys: 0, loop: 0})
	done := make(chan []ChainIssue, 1)
	go func() {
		issues, _, _ := CheckPrivateChain(loop, me, ChainOptions{Owner: ownerAs(owners)})
		done <- issues
	}()
	select {
	case issues := <-done:
		if kinds(issues)[loop] != ChainSymlink {
			t.Fatalf("a self-loop is not refused at the cap: %v", paths(issues))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the walk of a self-loop did not terminate (the link cap is gone)")
	}
}
