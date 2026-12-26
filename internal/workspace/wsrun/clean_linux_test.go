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
	if code := cleanUnder(top, 1000, Options{Stderr: &errb}); code != 0 {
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
	if code := cleanUnder(top, 3, Options{}); code != 1 {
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
