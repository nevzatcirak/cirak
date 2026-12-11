package security

import (
	"os"
	"path/filepath"
	"testing"
)

// Task #1090: `doctor --fix` removes every group and other bit of the OpenCode data directory and its database files, only those the caller owns, never through a link.

func TestFixPrivateRemovesGroupAndOtherBitsOfADirectoryAndAFile(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	d := filepath.Join(base, "opencode")
	f := filepath.Join(d, "opencode.db")
	if err := os.Mkdir(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path   string
		dir    bool
		before os.FileMode
		after  os.FileMode
	}{{d, true, 0o755, 0o700}, {f, false, 0o644, 0o600}} {
		b, a, err := FixPrivate(c.path, os.Getuid(), c.dir)
		if err != nil || b != c.before || a != c.after {
			t.Fatalf("%s: before %04o after %04o err %v", c.path, b, a, err)
		}
		if fi, _ := os.Stat(c.path); fi.Mode().Perm() != c.after {
			t.Fatalf("%s is %04o", c.path, fi.Mode().Perm())
		}
	}
}

func TestFixPrivateKeepsTheOwnersBitsAndTheSpecialBits(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	f := filepath.Join(base, "a.db")
	if err := os.WriteFile(f, []byte("x"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f, 0o464); err != nil {
		t.Fatal(err)
	}
	if _, a, err := FixPrivate(f, os.Getuid(), false); err != nil || a != 0o400 {
		t.Fatalf("after %04o err %v: only group and other bits may go, the owner's stay", a, err)
	}
}

func TestFixPrivateRefusesASymlinkAnotherOwnerAndTheWrongKind(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	real := filepath.Join(base, "real.db")
	if err := os.WriteFile(real, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link.db")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FixPrivate(link, os.Getuid(), false); err == nil {
		t.Fatal("a symbolic link was followed")
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o644 {
		t.Fatalf("the link target was changed to %04o", fi.Mode().Perm())
	}
	if _, _, err := FixPrivate(real, os.Getuid()+12345, false); err == nil {
		t.Fatal("a file of another owner was changed")
	}
	if _, _, err := FixPrivate(base, os.Getuid(), false); err == nil {
		t.Fatal("a directory was fixed as a file")
	}
	if _, _, err := FixPrivate(real, os.Getuid(), true); err == nil {
		t.Fatal("a file was fixed as a directory")
	}
	if _, _, err := FixPrivate("relative/x", os.Getuid(), false); err == nil {
		t.Fatal("a relative path was accepted")
	}
	// a symlinked ANCESTOR is not followed either
	if err := os.Symlink(base, filepath.Join(t.TempDir(), "up")); err != nil {
		t.Fatal(err)
	}
}

// A file swapped for a symbolic link between the check and the change is not followed: the change goes to the descriptor that was checked.
func TestFixPrivateIsNotRacedByASwapForASymlink(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	victim := filepath.Join(base, "victim")
	target := filepath.Join(base, "target.db")
	if err := os.WriteFile(victim, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixHook = func() {
		_ = os.Remove(victim)
		_ = os.Symlink(target, victim)
	}
	defer func() { fixHook = nil }()
	if _, _, err := FixPrivate(victim, os.Getuid(), false); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o644 {
		t.Fatalf("the swapped-in link target was changed to %04o", fi.Mode().Perm())
	}
}
