//go:build unix

package claudecode

import (
	"os"
	"path/filepath"
	"testing"
)

// The same resolution over the real filesystem (a temp HOME and a temp root): the production TreeFS finds a session in a
// subdirectory, refuses a symlinked project directory and never needs to open a transcript (it has no way to).
func TestOSTreeResolvesOverARealTree(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	root := filepath.Join(base, "srv", "app")
	sub := filepath.Join(root, "sub")
	for _, d := range []string{filepath.Join(home, ".claude", "projects"), sub} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	name := encode(sub)
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects", name), 0o700); err != nil {
		t.Fatal(err)
	}
	// the transcript is never read: a FIFO would block an open, so use a FIFO-free fixture and only prove the call returns
	tr := filepath.Join(home, ".claude", "projects", name, dUUID1+".jsonl")
	if err := os.WriteFile(tr, []byte("not read"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &Discovery{FS: OSTree{}, Home: home, Roots: []string{root}}
	a, err := d.Resolve(t.Context(), dUUID1)
	if err != nil {
		t.Fatalf("Resolve over a real tree: %v", err)
	}
	if a.Dir != sub || a.Transcript != tr {
		t.Fatalf("admitted %+v", a)
	}
	if err := a.Recheck(OSTree{}); err != nil {
		t.Fatalf("recheck of an untouched real chain: %v", err)
	}
	// replacing the project directory changes its inode: the recheck refuses
	if err := os.Remove(tr); err == nil {
		_ = os.WriteFile(tr, []byte("x"), 0o600)
	}
	if err := os.Remove(tr); err != nil {
		t.Fatal(err)
	}
	if err := a.Recheck(OSTree{}); err == nil {
		t.Fatal("a vanished transcript passed the recheck on a real tree")
	}
	// a symlinked project directory is never followed
	if err := os.Remove(sub); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(base, "elsewhere")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, sub); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tr, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Resolve(t.Context(), dUUID1); err == nil {
		t.Fatal("a symlinked project directory was admitted over a real tree")
	}
}
