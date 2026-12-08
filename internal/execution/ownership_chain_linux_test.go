//go:build linux

package execution

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// ADR-032 S1: the writer lock directory is checked as a private path chain, so a group-writable ancestor refuses the start with the
// component named and the fix command; the 0700 leaf alone is not enough.
func TestLockDirRefusesAGroupWritableAncestor(t *testing.T) {
	base := t.TempDir()
	shared := filepath.Join(base, "shared")
	leaf := filepath.Join(shared, "locks")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o775); err != nil {
		t.Fatal(err)
	}
	fd, err := openLockDir(leaf)
	if err == nil {
		syscall.Close(fd)
		t.Fatal("a group-writable ancestor was accepted")
	}
	if !strings.Contains(err.Error(), shared+" is group- or other-writable") || !strings.Contains(err.Error(), "cirak doctor --fix") {
		t.Fatalf("the refusal does not name the component and the fix: %v", err)
	}
	if err := os.Chmod(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	fd, err = openLockDir(leaf)
	if err != nil {
		t.Fatalf("a clean chain was refused: %v", err)
	}
	syscall.Close(fd)
}

// R950-FIX-3 (A #966 finding 1): the start never checks one string and opens another. A path that is not clean is refused before anything is
// checked or opened. Shape: <T>/x/link/../locks, link -> <T>/aw/sub with aw 0777; the kernel opens <T>/aw/locks, the lexical form is <T>/x/locks.
func TestLockDirRefusesAnUncleanPathItWouldOpenElsewhere(t *testing.T) {
	T := t.TempDir()
	for _, d := range []string{"x", "x/locks", "aw", "aw/sub", "aw/locks"} {
		if err := os.MkdirAll(filepath.Join(T, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(T, "aw"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(T, "aw", "sub"), filepath.Join(T, "x", "link")); err != nil {
		t.Fatal(err)
	}
	fd, err := openLockDir(T + "/x/link/../locks")
	if err == nil {
		syscall.Close(fd)
		t.Fatal("an unclean path was checked in one form and opened in another")
	}
	fd, err = openLockDir(filepath.Join(T, "x", "locks"))
	if err != nil {
		t.Fatalf("a clean private path was refused: %v", err)
	}
	syscall.Close(fd)
}
