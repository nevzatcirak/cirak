//go:build linux

package wsrun

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// FIX-NO-REPO-REMOVE (task #2812): a /work that is no repository at all (a workspace made and never cloned into) exports as files; the files that lie beside the repositories of a layout-2 /work are
// kept the same way; the helper's failures say which step failed in a closed exit code.

func TestExportOfAnEmptyWorkTreeIsAnEmptyTarAndTheWordNoRepository(t *testing.T) {
	w := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(w, 0o755); err != nil {
		t.Fatal(err)
	}
	code, s, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if n := tarNames(t, filepath.Join(s, ExportFiles)); len(n) != 0 {
		t.Errorf("an empty tree has %d entries in its tar", len(n))
	}
	if b, _ := os.ReadFile(filepath.Join(s, ExportLayout)); string(b) != LayoutNoRepository+"\n" {
		t.Errorf("layout %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(s, ExportStashes)); string(b) != "0\n" {
		t.Errorf("stashes %q", b)
	}
	for _, n := range []string{ExportBundle, ExportDiff, ExportUntracked, ExportRepos} {
		if _, err := os.Stat(filepath.Join(s, n)); err == nil {
			t.Errorf("%s exists", n)
		}
	}
}

func TestExportOfAWorkTreeWithFilesAndNoRepositoryKeepsThemAsFilesAndLinksAsLinks(t *testing.T) {
	w := filepath.Join(t.TempDir(), "work")
	write(t, filepath.Join(w, "notes.txt"), "hello\n")
	write(t, filepath.Join(w, "deep", "er", "x.go"), "package x\n")
	if err := os.Symlink("/etc/passwd", filepath.Join(w, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("deep", filepath.Join(w, "dirlink")); err != nil { // a link to a directory is a link, its files are not read through it
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(w, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, s, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	n := tarNames(t, filepath.Join(s, ExportFiles))
	for _, want := range []string{"notes.txt", "deep/er/x.go", "link", "dirlink"} {
		if n[want] == nil {
			t.Errorf("no %s in %v", want, n)
		}
	}
	if len(n) != 4 {
		t.Errorf("%d entries (a fifo and a directory are not kept): %v", len(n), n)
	}
	if h := n["link"]; h == nil || h.Linkname != "/etc/passwd" {
		t.Errorf("the link is not kept as a link: %+v", h)
	}
	if b, _ := os.ReadFile(filepath.Join(s, ExportLayout)); string(b) != LayoutNoRepository+"\n" {
		t.Errorf("layout %q", b)
	}
}

func TestExportOfAWorkTreeWithNoRepositoryIsRefusedOverItsBound(t *testing.T) {
	w := filepath.Join(t.TempDir(), "work")
	write(t, filepath.Join(w, "big.bin"), strings.Repeat("x", 5000))
	if code, _, _ := runExport(t, w, 2000); code != ExitExportOverBound {
		t.Errorf("exit %d, want the over-bound code", code)
	}
}

// The files that lie beside the repositories of a layout-2 work tree are kept (they were left out without a word); the files inside a repository stay that repository's.
func TestExportOfALayout2WorkTreeKeepsTheFilesBesideItsRepositories(t *testing.T) {
	top := t.TempDir()
	r := filepath.Join(top, "main")
	write(t, filepath.Join(r, "a.txt"), "a\n")
	gitIn(t, r, "init", "-q")
	gitIn(t, r, "add", "-A")
	gitIn(t, r, "commit", "-q", "-m", "a")
	write(t, filepath.Join(top, "stray.txt"), "x\n")
	write(t, filepath.Join(top, "not-a-repo", "y.txt"), "y\n")
	if err := os.Symlink(r, filepath.Join(top, "linked")); err != nil {
		t.Fatal(err)
	}
	code, s, se := runExport(t, top, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	n := tarNames(t, filepath.Join(s, ExportFiles))
	if len(n) != 3 || n["stray.txt"] == nil || n["not-a-repo/y.txt"] == nil || n["linked"] == nil || n["main/a.txt"] != nil {
		t.Errorf("%v", n)
	}
	if _, err := os.Stat(filepath.Join(s, ExportLayout)); err == nil {
		t.Error("a work tree with a repository says no repository")
	}
	// no loose file: no tar
	top2 := t.TempDir()
	r2 := filepath.Join(top2, "main")
	write(t, filepath.Join(r2, "a.txt"), "a\n")
	gitIn(t, r2, "init", "-q")
	gitIn(t, r2, "add", "-A")
	gitIn(t, r2, "commit", "-q", "-m", "a")
	_, s2, _ := runExport(t, top2, 1<<20)
	if _, err := os.Stat(filepath.Join(s2, ExportFiles)); err == nil {
		t.Error("a tar of nothing beside the repositories")
	}
}

func TestTheFilesBesideRepositoriesAndTheRepositoriesShareOneBound(t *testing.T) {
	top := t.TempDir()
	r := filepath.Join(top, "main")
	write(t, filepath.Join(r, "a.txt"), "a\n")
	gitIn(t, r, "init", "-q")
	gitIn(t, r, "add", "-A")
	gitIn(t, r, "commit", "-q", "-m", "a")
	write(t, filepath.Join(top, "big.bin"), strings.Repeat("x", 3000))
	// the sizes of what is written when nothing is in the way
	_, s, _ := runExport(t, top, 1<<20)
	var sum int64
	for _, n := range []string{"main." + ExportBundle, "main." + ExportDiff, "main." + ExportUntracked, ExportFiles} {
		fi, err := os.Stat(filepath.Join(s, n))
		if err != nil {
			t.Fatal(err)
		}
		sum += fi.Size()
	}
	// one byte less than all of them together: each file alone fits, the sum does not (the budget is the whole scratch directory's, FIX-2082)
	if code, _, _ := runExport(t, top, sum-1); code != ExitExportOverBound {
		t.Errorf("exit %d at %d bytes, want the over-bound code", code, sum-1)
	}
	if code, _, se := runExport(t, top, sum); code != 0 {
		t.Errorf("exit %d at %d bytes: %s", code, sum, se)
	}
}

// A step that fails says which one: the exit code is the closed word of its part (the repository's git, the files, the lists), never one number for all.
func TestAnExportThatFailsSaysWhichPartFailedInItsExitCode(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	// the files: a regular file that cannot be read
	w := filepath.Join(t.TempDir(), "work")
	write(t, filepath.Join(w, "locked.txt"), "x\n")
	if err := os.Chmod(filepath.Join(w, "locked.txt"), 0); err != nil {
		t.Fatal(err)
	}
	if code, _, se := runExport(t, w, 1<<20); code != ExitExportFiles || !strings.Contains(se, "files") {
		t.Errorf("exit %d (%q), want the files code", code, se)
	}
	// the repository: a git that cannot run in a work tree whose .git is not one
	bad := filepath.Join(t.TempDir(), "work")
	write(t, filepath.Join(bad, ".git", "HEAD"), "garbage\n")
	if code, _, se := runExport(t, bad, 1<<20); code != ExitExportRepo || !strings.Contains(se, "repository") {
		t.Errorf("exit %d (%q), want the repository code", code, se)
	}
}
