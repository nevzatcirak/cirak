//go:build unix

package overlay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-032 S1: the overlay directory is checked as a private path chain.
func TestOverlayDirRefusesAGroupWritableAncestor(t *testing.T) {
	base := t.TempDir()
	shared := filepath.Join(base, "shared")
	dir := filepath.Join(shared, "overlay")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	s := &Store{dir: dir}
	err := s.openDir()
	if err == nil {
		s.root.Close()
		t.Fatal("a world-writable ancestor was accepted")
	}
	if !strings.Contains(err.Error(), shared+" is group- or other-writable") || !strings.Contains(err.Error(), "cirak doctor --fix") {
		t.Fatalf("the refusal does not name the component and the fix: %v", err)
	}
}

// R950-FIX-3 (A #966 finding 1): an unclean overlay path is refused (checked and opened as the same string).
func TestOverlayDirRefusesAnUncleanPathItWouldOpenElsewhere(t *testing.T) {
	T := t.TempDir()
	for _, d := range []string{"x", "x/ov", "aw", "aw/sub", "aw/ov"} {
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
	s := &Store{dir: T + "/x/link/../ov"}
	if err := s.openDir(); err == nil {
		s.root.Close()
		t.Fatal("an unclean overlay path was accepted")
	}
	ok := &Store{dir: filepath.Join(T, "x", "ov")}
	if err := ok.openDir(); err != nil {
		t.Fatalf("a clean private overlay path was refused: %v", err)
	}
	ok.root.Close()
}
