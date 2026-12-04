//go:build unix

package security

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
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
