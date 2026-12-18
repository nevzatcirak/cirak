//go:build unix

package claudewire

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"golang.org/x/sys/unix"
)

const (
	rmUUID1 = "11111111-1111-4111-8111-111111111111"
	rmUUID2 = "22222222-2222-4222-8222-222222222222"
)

// rmEncode is the CLI's project-directory name rule (claudecode's encode): every byte outside [A-Za-z0-9] becomes '-'.
func rmEncode(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b[i] = '-'
		}
	}
	return string(b)
}

// ADR-036 S2 over a REAL temporary HOME (never the service user's): the five documented targets go, everything else stays, every unlink is
// recorded and lies under the configuration directory, and a symlinked component refuses the whole removal before anything is unlinked.

type rmTree struct {
	t                *testing.T
	base, home, cfg  string
	nameDir, outside string
	adm              claudecode.Admitted
	unlinked         []string
}

func newRmTree(t *testing.T) *rmTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &rmTree{t: t, base: base, home: filepath.Join(base, "home"), outside: filepath.Join(base, "outside")}
	r.cfg = filepath.Join(r.home, ".claude")
	root := filepath.Join(base, "srv", "app")
	r.nameDir = filepath.Join(r.cfg, "projects", rmEncode(root))
	files := map[string]string{
		filepath.Join(r.nameDir, rmUUID1+".jsonl"):                          "transcript",
		filepath.Join(r.nameDir, rmUUID1, "subagents", "agent-1.jsonl"):     "sub",
		filepath.Join(r.nameDir, rmUUID1, "tool-results", "deep", "a", "b"): "deep",
		filepath.Join(r.cfg, "file-history", rmUUID1, "f1@v1"):              "fh",
		filepath.Join(r.cfg, "uploads", rmUUID1, "img.png"):                 "up",
		filepath.Join(r.cfg, "dev-mods", rmUUID1, "m.json"):                 "dm",
		// kept: the other session, the unverified and undocumented paths, and a sentinel outside the configuration directory
		filepath.Join(r.nameDir, rmUUID2+".jsonl"):               "other",
		filepath.Join(r.nameDir, rmUUID2, "subagents", "x"):      "other",
		filepath.Join(r.cfg, "file-history", rmUUID2, "f"):       "other",
		filepath.Join(r.cfg, "session-env", rmUUID1, "env"):      "kept",
		filepath.Join(r.cfg, "shell-snapshots", "snap-"+rmUUID1): "kept",
		filepath.Join(r.cfg, "history.jsonl"):                    rmUUID1,
		filepath.Join(r.outside, "secret"):                       "sentinel",
		filepath.Join(root, "repo.go"):                           "repo",
	}
	for p, body := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := &claudecode.Discovery{FS: claudecode.OSTree{}, Home: r.home, Roots: []string{root}}
	if r.adm, err = d.Resolve(t.Context(), rmUUID1); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	return r
}

func (r *rmTree) exists(rel ...string) bool {
	_, err := os.Lstat(filepath.Join(rel...))
	return err == nil
}

func (r *rmTree) remove() (claudecode.Removal, error) {
	return RemoveSession(r.adm, func(p string) { r.unlinked = append(r.unlinked, p) })
}

// kept checks every path that is never removed.
func (r *rmTree) kept() {
	r.t.Helper()
	for _, p := range []string{
		filepath.Join(r.nameDir, rmUUID2+".jsonl"), filepath.Join(r.nameDir, rmUUID2, "subagents", "x"), filepath.Join(r.cfg, "file-history", rmUUID2, "f"),
		filepath.Join(r.cfg, "session-env", rmUUID1, "env"), filepath.Join(r.cfg, "shell-snapshots", "snap-"+rmUUID1), filepath.Join(r.cfg, "history.jsonl"),
		filepath.Join(r.outside, "secret"), filepath.Join(r.base, "srv", "app", "repo.go"),
	} {
		if !r.exists(p) {
			r.t.Errorf("%s was removed", p)
		}
	}
	for _, u := range r.unlinked {
		if !strings.HasPrefix(u, r.cfg+"/") {
			r.t.Errorf("an unlink outside the configuration directory: %s", u)
		}
	}
}

func TestRemoveSessionRemovesTheFiveTargetsAndNothingElse(t *testing.T) {
	r := newRmTree(t)
	if err := CheckRemoval(r.adm); err != nil {
		t.Fatalf("check: %v", err)
	}
	res, err := r.remove()
	if err != nil || res.Present != 0 || res.ConfigRoot != r.cfg {
		t.Fatalf("remove: %+v %v", res, err)
	}
	sort.Strings(res.Removed)
	want := []string{"dev-mods/" + rmUUID1, "file-history/" + rmUUID1, "projects/" + filepath.Base(r.nameDir) + "/" + rmUUID1, "projects/" + filepath.Base(r.nameDir) + "/" + rmUUID1 + ".jsonl", "uploads/" + rmUUID1}
	sort.Strings(want)
	if strings.Join(res.Removed, ",") != strings.Join(want, ",") {
		t.Fatalf("removed %v, want %v", res.Removed, want)
	}
	for _, p := range []string{filepath.Join(r.nameDir, rmUUID1+".jsonl"), filepath.Join(r.nameDir, rmUUID1), filepath.Join(r.cfg, "file-history", rmUUID1), filepath.Join(r.cfg, "uploads", rmUUID1), filepath.Join(r.cfg, "dev-mods", rmUUID1)} {
		if r.exists(p) {
			t.Errorf("%s is still present", p)
		}
	}
	// the parents stay
	for _, p := range []string{r.nameDir, filepath.Join(r.cfg, "file-history"), filepath.Join(r.cfg, "uploads"), filepath.Join(r.cfg, "dev-mods")} {
		if !r.exists(p) {
			t.Errorf("the parent %s was removed", p)
		}
	}
	if len(r.unlinked) < 10 || r.unlinked[len(r.unlinked)-1] != filepath.Join(r.nameDir, rmUUID1+".jsonl") {
		t.Fatalf("unlinks %v: the transcript must be the last", r.unlinked)
	}
	r.kept()
}

func TestRemoveSessionWithoutTheOptionalDirectories(t *testing.T) {
	r := newRmTree(t)
	for _, d := range []string{filepath.Join(r.cfg, "uploads", rmUUID1), filepath.Join(r.cfg, "dev-mods")} {
		if err := os.RemoveAll(d); err != nil {
			t.Fatal(err)
		}
	}
	if res, err := r.remove(); err != nil || res.Present != 0 || len(res.Removed) != 3 {
		t.Fatalf("remove: %+v %v", res, err)
	}
	r.kept()
}

func TestRemoveSessionRefusesASymlinkedComponent(t *testing.T) {
	victim := func(r *rmTree) string { // a directory outside the store that a symlink points at
		d := filepath.Join(r.outside, "victim")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "keep"), []byte("k"), 0o600); err != nil {
			t.Fatal(err)
		}
		return d
	}
	swap := func(r *rmTree, p string) { // p becomes a symlink to the victim
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim(r), p); err != nil {
			t.Fatal(err)
		}
	}
	for name, at := range map[string]func(*rmTree) string{
		"file-history/<uuid>":      func(r *rmTree) string { return filepath.Join(r.cfg, "file-history", rmUUID1) },
		"uploads (a parent)":       func(r *rmTree) string { return filepath.Join(r.cfg, "uploads") },
		"projects/<name>/<uuid>/":  func(r *rmTree) string { return filepath.Join(r.nameDir, rmUUID1) },
		"dev-mods/<uuid> (a file)": nil,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRmTree(t)
			if at != nil {
				swap(r, at(r))
			} else { // a regular file where a directory belongs
				p := filepath.Join(r.cfg, "dev-mods", rmUUID1)
				_ = os.RemoveAll(p)
				if err := os.WriteFile(p, []byte("f"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := CheckRemoval(r.adm); !errors.Is(err, claudecode.ErrUnsafeComponent) {
				t.Fatalf("check: %v, want claudecode.ErrUnsafeComponent", err)
			}
			res, err := r.remove()
			if !errors.Is(err, claudecode.ErrUnsafeComponent) || len(res.Removed) != 0 || len(r.unlinked) != 0 {
				t.Fatalf("remove: %+v %v (unlinked %v), want a refusal before any unlink", res, err, r.unlinked)
			}
			if !r.exists(r.adm.Transcript) || (at != nil && !r.exists(filepath.Join(r.outside, "victim", "keep"))) {
				t.Fatal("a refused removal removed something")
			}
			r.kept()
		})
	}
}

func TestRemoveSessionUnlinksASymlinkEntryWithoutFollowingIt(t *testing.T) {
	r := newRmTree(t)
	link := filepath.Join(r.cfg, "uploads", rmUUID1, "link")
	if err := os.Symlink(filepath.Join(r.outside, "secret"), link); err != nil {
		t.Fatal(err)
	}
	dlink := filepath.Join(r.nameDir, rmUUID1, "dirlink")
	if err := os.Symlink(r.outside, dlink); err != nil {
		t.Fatal(err)
	}
	if res, err := r.remove(); err != nil || res.Present != 0 {
		t.Fatalf("remove: %+v %v", res, err)
	}
	if r.exists(link) || r.exists(dlink) {
		t.Fatal("a symlink entry is still present")
	}
	r.kept() // the targets of the links (the sentinel and the outside directory) are untouched
}

func TestRemoveSessionRefusesAChangedChain(t *testing.T) {
	r := newRmTree(t)
	tr := r.adm.Transcript
	if err := os.WriteFile(tr+".new", []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tr+".new", tr); err != nil { // same path, another inode (the old one is still allocated when the new one is made)
		t.Fatal(err)
	}
	if err := CheckRemoval(r.adm); !errors.Is(err, claudecode.ErrChainChanged) {
		t.Fatalf("check: %v, want claudecode.ErrChainChanged", err)
	}
	if _, err := r.remove(); !errors.Is(err, claudecode.ErrChainChanged) || len(r.unlinked) != 0 {
		t.Fatalf("remove: %v (unlinked %v)", err, r.unlinked)
	}
	if !r.exists(tr) || !r.exists(r.cfg, "file-history", rmUUID1, "f1@v1") {
		t.Fatal("a refused removal removed something")
	}
	if _, err := RemoveSession(claudecode.Admitted{UUID: rmUUID1}, nil); err == nil {
		t.Fatal("an admission without a chain was accepted")
	}
}

func TestRemoveSessionRefusesOverItsBound(t *testing.T) {
	r := newRmTree(t)
	deep := filepath.Join(r.cfg, "uploads", rmUUID1)
	for i := 0; i < claudecode.RemoveMaxDepth+1; i++ {
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.remove(); !errors.Is(err, claudecode.ErrRemovalBound) || len(r.unlinked) != 0 {
		t.Fatalf("remove over the depth bound: %v (unlinked %d)", err, len(r.unlinked))
	}
	r.kept()
}

// The production Harness carries the removal delete_session needs (the MCP layer asserts these methods on the adapter).
func TestHarnessHasTheRemoval(t *testing.T) {
	var h any = (*Harness)(nil)
	if _, ok := h.(interface {
		CheckRemoval(claudecode.Admitted) error
		RemoveSession(claudecode.Admitted, func(string)) (claudecode.Removal, error)
		ReserveLifecycle(string) (func(), error)
	}); !ok {
		t.Fatal("the Harness lacks the removal, or the lifecycle reservation")
	}
}

// A directory of the chain replaced at the same path (a new inode, the same contents) is a changed chain: nothing is removed.
func TestRemoveSessionRefusesAReplacedChainDirectory(t *testing.T) {
	r := newRmTree(t)
	old := r.nameDir + ".old"
	if err := os.Rename(r.nameDir, old); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.nameDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{rmUUID1 + ".jsonl", rmUUID1, rmUUID2 + ".jsonl", rmUUID2} {
		if err := os.Rename(filepath.Join(old, n), filepath.Join(r.nameDir, n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckRemoval(r.adm); !errors.Is(err, claudecode.ErrChainChanged) {
		t.Fatalf("check: %v, want ErrChainChanged", err)
	}
	if _, err := r.remove(); !errors.Is(err, claudecode.ErrChainChanged) || len(r.unlinked) != 0 {
		t.Fatalf("remove: %v (unlinked %v)", err, r.unlinked)
	}
}

// #1265 P3 (C's N1 and A's F1, F2, F4; task #1273): the removal is bounded on its own, refuses a directory it could not empty before the first
// unlink, and the three device checks are pinned through the stat seam (a second device cannot be built in a temporary tree).

// withStat replaces the stat seam for one test; mod sees every result and may change it.
func withStat(t *testing.T, fstat func(fd int, st *unix.Stat_t), fstatat func(dirfd int, name string, st *unix.Stat_t)) {
	t.Helper()
	of, ofa := fstatFn, fstatatFn
	t.Cleanup(func() { fstatFn, fstatatFn = of, ofa })
	if fstat != nil {
		fstatFn = func(fd int, st *unix.Stat_t) error {
			err := of(fd, st)
			if err == nil {
				fstat(fd, st)
			}
			return err
		}
	}
	if fstatat != nil {
		fstatatFn = func(dirfd int, name string, st *unix.Stat_t, flags int) error {
			err := ofa(dirfd, name, st, flags)
			if err == nil {
				fstatat(dirfd, name, st)
			}
			return err
		}
	}
}

func inoOf(t *testing.T, p string) uint64 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(p, &st); err != nil {
		t.Fatal(err)
	}
	return uint64(st.Ino) //nolint:unconvert
}

// wantRefusedBeforeAnyUnlink is the property every refusal keeps: nothing unlinked, every target and the transcript still there.
func (r *rmTree) wantRefusedBeforeAnyUnlink(err error, want error) {
	r.t.Helper()
	if !errors.Is(err, want) || len(r.unlinked) != 0 {
		r.t.Fatalf("remove: %v (want %v), unlinked %d", err, want, len(r.unlinked))
	}
	for _, p := range []string{filepath.Join(r.nameDir, rmUUID1+".jsonl"), filepath.Join(r.nameDir, rmUUID1), filepath.Join(r.cfg, "file-history", rmUUID1),
		filepath.Join(r.cfg, "uploads", rmUUID1), filepath.Join(r.cfg, "dev-mods", rmUUID1)} {
		if !r.exists(p) {
			r.t.Errorf("%s was removed by a refused removal", p)
		}
	}
	r.kept()
}

// N1: a tree that grows deeper than the bound after the check is not removed unbounded; the removal stops and the transcript stays.
func TestRemoveSessionBoundsATreeThatGrowsAfterTheCheck(t *testing.T) {
	r := newRmTree(t)
	grown := false
	_, err := RemoveSession(r.adm, func(p string) {
		r.unlinked = append(r.unlinked, p)
		if !grown { // just before the first unlink: the check is over
			grown = true
			deep := filepath.Join(r.cfg, "dev-mods", rmUUID1)
			for i := 0; i < claudecode.RemoveMaxDepth+2; i++ {
				deep = filepath.Join(deep, "d")
			}
			if err := os.MkdirAll(deep, 0o700); err != nil {
				t.Fatal(err)
			}
		}
	})
	if !errors.Is(err, claudecode.ErrRemovalBound) {
		t.Fatalf("remove of a tree grown past the depth bound: %v", err)
	}
	if !r.exists(r.nameDir, rmUUID1+".jsonl") {
		t.Error("the transcript was removed although the removal stopped")
	}
	r.kept()
}

// N1/F4: the entry bound applies while removing, and a directory is not read past the budget.
func TestRemoveTreeAndWalkTreeStopAtTheEntryBudget(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 5; i++ {
		if err := os.WriteFile(filepath.Join(dir, "f"+string(rune('a'+i))), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pfd, err := unix.Open(filepath.Dir(dir), dirFlags, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pfd)
	var st unix.Stat_t
	if err := unix.Fstat(pfd, &st); err != nil {
		t.Fatal(err)
	}
	budget := 3
	if err := walkTree(pfd, filepath.Base(dir), uint64(st.Dev), 0, &budget); !errors.Is(err, claudecode.ErrRemovalBound) { //nolint:unconvert
		t.Fatalf("walkTree over the budget: %v", err)
	}
	budget = 3
	var unlinked int
	err = removeTree(pfd, filepath.Base(dir), dir, uint64(st.Dev), 0, &budget, func(string) { unlinked++ }) //nolint:unconvert
	if !errors.Is(err, claudecode.ErrRemovalBound) || unlinked != 0 {
		t.Fatalf("removeTree over the budget: %v (unlinked %d)", err, unlinked)
	}
	for max, want := range map[int]int{4: -1, 5: 5} { // a fresh fd each time: the dup names reads through shares the offset
		dfd, err := unix.Open(dir, dirFlags, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := names(dfd, max)
		_ = unix.Close(dfd)
		if want < 0 && (got != nil || !errors.Is(err, claudecode.ErrRemovalBound)) || want >= 0 && (len(got) != want || err != nil) {
			t.Errorf("names(max %d): %v %v", max, got, err)
		}
	}
}

// F1: a directory the removal could not empty (or a target whose parent it could not write) refuses before the first unlink.
func TestRemoveSessionRefusesAnUnwritableDirectoryBeforeAnyUnlink(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the mode bits")
	}
	for name, rel := range map[string][]string{
		"a read-only subdirectory": {"projects-sub"},
		"a read-only target":       {"uploads", rmUUID1},
		"a read-only store":        {"file-history"},
		"a read-only project dir":  {"name-dir"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRmTree(t)
			var p string
			switch rel[0] {
			case "projects-sub":
				p = filepath.Join(r.nameDir, rmUUID1, "subagents")
			case "name-dir":
				p = r.nameDir
			default:
				p = filepath.Join(append([]string{r.cfg}, rel...)...)
			}
			if err := os.Chmod(p, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o700) })
			_, err := r.remove()
			_ = os.Chmod(p, 0o700)
			r.wantRefusedBeforeAnyUnlink(err, claudecode.ErrUnsafeComponent)
		})
	}
}

// F2: each device check, reached through the seam.
func TestRemoveSessionRefusesAnotherDeviceAtEveryLevel(t *testing.T) {
	t.Run("a store directory on another device", func(t *testing.T) {
		r := newRmTree(t)
		ino := inoOf(t, filepath.Join(r.cfg, "uploads"))
		withStat(t, func(_ int, st *unix.Stat_t) {
			if uint64(st.Ino) == ino { //nolint:unconvert
				st.Dev++
			}
		}, nil)
		_, err := r.remove()
		r.wantRefusedBeforeAnyUnlink(err, claudecode.ErrUnsafeComponent)
	})
	t.Run("a target on another device", func(t *testing.T) {
		r := newRmTree(t)
		ino := inoOf(t, filepath.Join(r.cfg, "file-history", rmUUID1))
		withStat(t, nil, func(_ int, _ string, st *unix.Stat_t) {
			if uint64(st.Ino) == ino { //nolint:unconvert
				st.Dev++
			}
		})
		_, err := r.remove()
		r.wantRefusedBeforeAnyUnlink(err, claudecode.ErrUnsafeComponent)
	})
	t.Run("a mount inside the session's data (the walk)", func(t *testing.T) {
		r := newRmTree(t)
		ino := inoOf(t, filepath.Join(r.nameDir, rmUUID1, "tool-results"))
		withStat(t, nil, func(_ int, _ string, st *unix.Stat_t) {
			if uint64(st.Ino) == ino { //nolint:unconvert
				st.Dev++
			}
		})
		_, err := r.remove()
		r.wantRefusedBeforeAnyUnlink(err, claudecode.ErrUnsafeComponent)
	})
	t.Run("a mount that appears after the check (the removal)", func(t *testing.T) {
		r := newRmTree(t)
		ino := inoOf(t, filepath.Join(r.nameDir, rmUUID1, "tool-results"))
		seen := 0 // the walk stats the directory once; the removal's stat is the second
		withStat(t, nil, func(_ int, _ string, st *unix.Stat_t) {
			if uint64(st.Ino) == ino { //nolint:unconvert
				if seen++; seen > 1 {
					st.Dev++
				}
			}
		})
		_, err := r.remove()
		if !errors.Is(err, claudecode.ErrUnsafeComponent) {
			t.Fatalf("remove with a mount after the check: %v", err)
		}
		if !r.exists(r.nameDir, rmUUID1, "tool-results", "deep", "a", "b") || !r.exists(r.nameDir, rmUUID1+".jsonl") {
			t.Error("the removal went into the other device or removed the transcript")
		}
		r.kept()
	})
}

// F4: the chunked read crosses chunk boundaries correctly and still refuses one entry past the bound.
func TestNamesReadsInChunksWithinItsBound(t *testing.T) {
	dir := t.TempDir()
	n := 2*namesChunk + 7
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(dir, "f"+strconv.Itoa(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for max, ok := range map[int]bool{n: true, n - 1: false} {
		fd, err := unix.Open(dir, dirFlags, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := names(fd, max)
		_ = unix.Close(fd)
		if ok && (len(got) != n || err != nil) || !ok && !errors.Is(err, claudecode.ErrRemovalBound) {
			t.Errorf("names(max %d) of %d entries: %d %v", max, n, len(got), err)
		}
	}
}

// N1: the removal's budget is shared across the directories it descends into, not reset per directory.
func TestRemoveTreeSharesItsBudgetAcrossSubdirectories(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"a", "b"} {
		for _, f := range []string{"1", "2"} {
			p := filepath.Join(dir, "top", sub, f)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	pfd, err := unix.Open(dir, dirFlags, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pfd)
	var st unix.Stat_t
	if err := unix.Fstat(pfd, &st); err != nil {
		t.Fatal(err)
	}
	budget := 5                                                                              // six entries below top: two directories and four files
	err = removeTree(pfd, "top", filepath.Join(dir, "top"), uint64(st.Dev), 0, &budget, nil) //nolint:unconvert
	if !errors.Is(err, claudecode.ErrRemovalBound) {
		t.Fatalf("removeTree of six entries with a budget of five: %v", err)
	}
}

// F1: with no projects/<name>/<uuid>/ directory, the project directory holding the transcript is still checked for write access.
func TestRemoveSessionRefusesAnUnwritableTranscriptDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the mode bits")
	}
	r := newRmTree(t)
	if err := os.RemoveAll(filepath.Join(r.nameDir, rmUUID1)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(r.nameDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(r.nameDir, 0o700) })
	_, err := r.remove()
	_ = os.Chmod(r.nameDir, 0o700)
	if !errors.Is(err, claudecode.ErrUnsafeComponent) || len(r.unlinked) != 0 || !r.exists(r.nameDir, rmUUID1+".jsonl") || !r.exists(r.cfg, "uploads", rmUUID1) {
		t.Fatalf("remove under a read-only project directory: %v (unlinked %d)", err, len(r.unlinked))
	}
}
