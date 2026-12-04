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
