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
