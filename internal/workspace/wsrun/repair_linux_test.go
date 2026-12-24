//go:build linux

package wsrun

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// CONTAINER-UID (#1763, item 3): the wrapper adds READ for the group (the mask of a file with a list) to the transcripts a program made with an explicit 0600.

func perm(t *testing.T, p string) os.FileMode {
	t.Helper()
	i, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return i.Mode().Perm()
}

func TestRepairMasksAddsOnlyReadToTheTreeAndNeverFollowsALink(t *testing.T) {
	root := t.TempDir()
	tree := filepath.Join(root, "projects")
	outsideDir := filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(tree, "a", "b"), outsideDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(d, 0o700)
	}
	_ = os.Chmod(filepath.Join(tree, "a"), 0o700)
	_ = os.Chmod(tree, 0o700)
	f1 := filepath.Join(tree, "a", "b", "s.jsonl")
	f2 := filepath.Join(tree, "a", "t.jsonl")
	f3 := filepath.Join(tree, "w.jsonl") // already group-writable: nothing is taken away
	outsideFile := filepath.Join(root, "outside.txt")
	for p, m := range map[string]os.FileMode{f1: 0o600, f2: 0o400, f3: 0o660, outsideFile: 0o600} {
		if err := os.WriteFile(p, []byte("x"), m); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(p, m)
	}
	if err := os.Symlink(outsideFile, filepath.Join(tree, "lnf")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(tree, "lnd")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../outside.txt", filepath.Join(tree, "a", "rel")); err != nil {
		t.Fatal(err)
	}
	n := repairMasks(tree)
	if n != 5 { // tree, a, b, s.jsonl, t.jsonl (w.jsonl already has it)
		t.Errorf("changed %d entries, want 5", n)
	}
	for p, want := range map[string]os.FileMode{tree: 0o750, filepath.Join(tree, "a"): 0o750, filepath.Join(tree, "a", "b"): 0o750, f1: 0o640, f2: 0o440, f3: 0o660} {
		if got := perm(t, p); got != want {
			t.Errorf("%s: %o, want %o", p, got, want)
		}
	}
	for _, p := range []string{outsideFile, outsideDir} { // never followed
		if got := perm(t, p); got != 0o600 && got != 0o700 {
			t.Errorf("%s was changed to %o", p, got)
		}
	}
	// nothing is made wider than read for the group, nothing for others, no write bit anywhere that was not there
	for _, p := range []string{f1, f2} {
		if perm(t, p)&0o027 != 0 {
			t.Errorf("%s: %o has a group write or an other bit", p, perm(t, p))
		}
	}
	if again := repairMasks(tree); again != 0 {
		t.Errorf("a second pass changed %d", again)
	}
	if repairMasks(filepath.Join(root, "absent")) != 0 {
		t.Error("a tree that is not there")
	}
}

func TestTheWrapperRepairsTheTranscriptTreeBeforeItsEndMarker(t *testing.T) {
	tree := filepath.Join(t.TempDir(), "projects")
	if err := os.Mkdir(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	// the periodic pass is far away (an hour): only the pass after the reap, before the marker, can have repaired what the short-lived child made
	r := start(t, "mk0600", "30", Options{Env: []string{"WSRUN_TREE=" + tree}, RepairDir: tree, RepairTick: time.Hour})
	code, res := r.wait(t, 20*time.Second)
	if code != 0 || res.Code != 0 || !res.GroupEmpty {
		t.Fatalf("code %d %+v", code, res)
	}
	if got := perm(t, filepath.Join(tree, "proj", "s.jsonl")); got != 0o640 {
		t.Errorf("the transcript is %o after the marker, want 640", got)
	}
	if got := perm(t, filepath.Join(tree, "proj")); got != 0o750 {
		t.Errorf("the directory is %o after the marker, want 750", got)
	}
}

func TestTheWrapperRepairsWhileTheRunLivesAndNotWithoutTheDirectory(t *testing.T) {
	tree := filepath.Join(t.TempDir(), "projects")
	if err := os.Mkdir(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	stop := startRepair(tree, 10*time.Millisecond)
	f := filepath.Join(tree, "live.jsonl")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200 && perm(t, f) != 0o640; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if got := perm(t, f); got != 0o640 {
		t.Errorf("a live transcript is %o: the periodic pass did not run", got)
	}
	stop()
	stop() // twice is fine
	// an Options without a RepairDir touches nothing
	other := filepath.Join(t.TempDir(), "x")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	r := start(t, "mk0600", "30", Options{Env: []string{"WSRUN_TREE=" + other}})
	if _, res := r.wait(t, 20*time.Second); res.Code != 0 {
		t.Fatalf("%+v", res)
	}
	if got := perm(t, filepath.Join(other, "proj", "s.jsonl")); got != 0o600 {
		t.Errorf("no RepairDir, yet the file is %o", got)
	}
	startRepair("", 0)()
}

// Review #1772 P2-2 (task #1777): a tree larger than one pass's budget is repaired completely by the following passes. The budget is lowered for the test (the shipped one is 20,000
// changes); the earlier code counted every entry looked at and never went past its first budget's worth, however many passes ran.
func TestAPassBudgetNeverStarvesTheEntriesPastIt(t *testing.T) {
	defer func(c, v int) { repairMaxChange, repairMaxVisit = c, v }(repairMaxChange, repairMaxVisit)
	repairMaxChange, repairMaxVisit = 50, 1000
	tree := filepath.Join(t.TempDir(), "projects")
	if err := os.MkdirAll(filepath.Join(tree, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	const n = 230 // more than four budgets, in two directories, past the batch size of one read
	for i := 0; i < n; i++ {
		dir := tree
		if i%2 == 1 {
			dir = filepath.Join(tree, "d")
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%04d.jsonl", i)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	changed := 0
	for pass := 1; pass <= 8; pass++ {
		c := repairMasks(tree)
		if c > repairMaxChange {
			t.Fatalf("pass %d changed %d, over the budget of %d", pass, c, repairMaxChange)
		}
		changed += c
		if c == 0 {
			break
		}
	}
	bad := 0
	_ = filepath.WalkDir(tree, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && perm(t, p)&0o040 == 0 {
			bad++
		}
		return nil
	})
	if bad != 0 {
		t.Errorf("%d of %d files never got the read bit (changed in total: %d)", bad, n, changed)
	}
	// the visit bound is a safety, and a pass over a tree of already-right entries changes nothing
	if repairMasks(tree) != 0 {
		t.Error("a further pass changed entries")
	}
}
