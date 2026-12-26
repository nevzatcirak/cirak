//go:build linux

package wsrun

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// cleanTree makes, under top, the two mounted directories of a cleaner container: `cache` with what Go's module cache leaves (directories 0555, files 0444), a tool's 0755
// directory, a FIFO and links that point out of it, and `work` with a plain tree. outside holds what the links point at: it must be untouched.
func cleanTree(t *testing.T) (top, outside string) {
	t.Helper()
	base := t.TempDir()
	top, outside = filepath.Join(base, "clean"), filepath.Join(base, "outside")
	for _, d := range []string{filepath.Join(top, "cache", "go-mod", "x@v1", "sub"), filepath.Join(top, "cache", "npm"), filepath.Join(top, "work", "repo"), filepath.Join(outside, "dir")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := []string{filepath.Join(top, "cache", "go-mod", "x@v1", "go.mod"), filepath.Join(top, "cache", "go-mod", "x@v1", "sub", "a.go"), filepath.Join(top, "cache", "npm", "p.tgz"),
		filepath.Join(top, "work", "repo", "main.go"), filepath.Join(outside, "keep"), filepath.Join(outside, "dir", "keep")}
	for _, f := range files {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(top, "cache", "npm", "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "keep"), filepath.Join(top, "cache", "npm", "to-file")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "dir"), filepath.Join(top, "cache", "to-dir")); err != nil {
		t.Fatal(err)
	}
	// Go's module cache: read-only files and directories, the innermost first so the walk above can still reach them
	for _, p := range []string{filepath.Join(top, "cache", "go-mod", "x@v1", "sub", "a.go"), filepath.Join(top, "cache", "go-mod", "x@v1", "go.mod")} {
		if err := os.Chmod(p, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(top, "cache", "go-mod", "x@v1", "sub"), filepath.Join(top, "cache", "go-mod", "x@v1"), filepath.Join(top, "cache", "go-mod")} {
		if err := os.Chmod(p, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { // whatever a failing run left, the test's own directory goes
		_ = filepath.Walk(base, func(p string, i os.FileInfo, err error) error {
			if err == nil && i.IsDir() {
				_ = os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	return top, outside
}

func TestCleanEmptiesEveryMountedDirectoryKeepsItAndFollowsNoLink(t *testing.T) {
	top, outside := cleanTree(t)
	var errb bytes.Buffer
	if code := cleanUnder(top, 1000, maxCleanDepth, Options{Stderr: &errb}); code != 0 {
		t.Fatalf("clean = %d (%s), want 0", code, errb.String())
	}
	for _, d := range []string{"cache", "work"} {
		es, err := os.ReadDir(filepath.Join(top, d))
		if err != nil {
			t.Fatalf("the mounted directory %s is gone: %v", d, err)
		}
		if len(es) != 0 {
			t.Errorf("%s still holds %d entries", d, len(es))
		}
	}
	for _, f := range []string{filepath.Join(outside, "keep"), filepath.Join(outside, "dir", "keep")} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("a link was followed: %s is gone (%v)", f, err)
		}
	}
}

func TestCleanStopsAtItsBoundAndSaysSo(t *testing.T) {
	top, _ := cleanTree(t)
	if code := cleanUnder(top, 3, maxCleanDepth, Options{}); code != 1 {
		t.Fatalf("a clean past its bound = %d, want 1", code)
	}
}

func TestCleanRefusesAnyOtherCommandLineAndTouchesNothing(t *testing.T) {
	for _, argv := range [][]string{{"clean"}, {"clean", "work"}, {"clean", "cache", "all"}, {"clean", "/clean"}, {"clean", ""}} {
		var errb bytes.Buffer
		if code := Run(argv, Options{Stderr: &errb}); code != 125 {
			t.Errorf("%q = %d, want 125", argv, code)
		}
	}
}

func TestCleanAcceptsOnlyTheTwoWordsAndRunsUnderTheFixedMount(t *testing.T) {
	if CleanMount != "/clean" || CleanCommand != "clean" || CleanCache != "cache" || CleanAll != "all" {
		t.Error("the cleaner's command line changed: change the provider's body and ADR-038 A12 with it")
	}
	// the fixed mount does not exist on a test host: the real word reaches the walk, which cannot open it, and that is a 1, never a 125
	if _, err := os.Stat(CleanMount); err == nil {
		t.Skip("this host has a /clean")
	}
	if code := Run([]string{"clean", "cache"}, Options{}); code != 1 {
		t.Errorf("clean cache with no mount = %d, want 1", code)
	}
}

// WS-CLEAN-2 (gate of #1918): a directory whose owner bits lack `r` (0300) or everything (0000) cannot be opened before its mode is changed. The owner can still change it: the
// walk makes it u+rwx through the root it is in (never a path outside it) and empties it, and a link put where the directory was is never followed.
func TestCleanEmptiesADirectoryItsOwnerCannotReadOrSearch(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a 0000 directory anyway: the case is the workspace's own non-root uid")
	}
	base := t.TempDir()
	top := filepath.Join(base, "clean")
	for _, mode := range []os.FileMode{0o300, 0o000, 0o100} {
		d := filepath.Join(top, "cache", "m"+mode.String()[1:], "inner")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "f"), []byte("x"), 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Dir(d), mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = filepath.Walk(base, func(p string, _ os.FileInfo, _ error) error { _ = os.Chmod(p, 0o755); return nil })
	})
	var errb bytes.Buffer
	if code := cleanUnder(top, 1000, maxCleanDepth, Options{Stderr: &errb}); code != 0 {
		t.Fatalf("clean = %d (%s): a directory of its own uid was left", code, errb.String())
	}
	if ents, err := os.ReadDir(filepath.Join(top, "cache")); err != nil || len(ents) != 0 {
		t.Fatalf("cache after the clean: %v %v", ents, err)
	}
}

// WS-CLEAN-2 (review #1921 P3-2): the walk has a depth bound besides its entry bound. Every level holds an open directory, so a tree deeper than the bound is not followed down: what is
// below is left, the clean says so (exit 1), and nothing above the bound is missed.
func TestCleanStopsAtItsDepthBoundAndSaysSo(t *testing.T) {
	base := t.TempDir()
	top := filepath.Join(base, "clean")
	deep := filepath.Join(top, "cache")
	for i := 0; i < 6; i++ {
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(top, "cache", "shallow"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var errb bytes.Buffer
	if code := cleanUnder(top, 1000, 3, Options{Stderr: &errb}); code != 1 {
		t.Fatalf("clean = %d past its depth bound, want 1", code)
	}
	if _, err := os.Stat(filepath.Join(deep, "f")); err != nil {
		t.Errorf("what is below the depth bound was touched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(top, "cache", "shallow")); err == nil {
		t.Errorf("an entry above the depth bound was left")
	}
	if code := cleanUnder(top, 1000, 16, Options{Stderr: &errb}); code != 0 {
		t.Fatalf("clean = %d within the bound", code)
	}
}
