package procfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D93 item 2 (task #1497): the parent pid is read from /proc/<pid>/stat, after the last ')' (the comm may hold spaces and parentheses), bounded.
func TestOSProcFSReadsTheParentPidFromStat(t *testing.T) {
	root := t.TempDir()
	pid := filepath.Join(root, "4242")
	if err := os.MkdirAll(pid, 0o755); err != nil {
		t.Fatal(err)
	}
	p := OSProcFS{Root: root}
	for body, want := range map[string]int{
		"4242 (claude) S 17 4242 4242 0 -1 4194560 1 0 0 0\n": 17,
		"4242 (a) b) (c) S 99 1 1 0\n":                        99, // a comm that holds ") "
		"4242 (x y) R 1 1 1\n":                                1,
	} {
		if err := os.WriteFile(filepath.Join(pid, "stat"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := p.PPid(4242); err != nil || got != want {
			t.Errorf("ppid of %q: %d %v, want %d", body, got, err, want)
		}
	}
	for _, bad := range []string{"4242 (claude S 17 1", "4242 (claude) S", "4242 (claude) S x 1", "4242 (claude) S -3 1", "", "4242 (claude) S 17 1 " + strings.Repeat("0 ", maxStat)} {
		if err := os.WriteFile(filepath.Join(pid, "stat"), []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := p.PPid(4242); err == nil {
			t.Errorf("a malformed stat %.40q gave ppid %d", bad, got)
		}
	}
	if _, err := p.PPid(4243); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing process: %v, want fs.ErrNotExist", err)
	}
	// the read goes through the bounded seam, never ReadFile (whose bound is the command line's)
	var asked int
	q := OSProcFS{Root: root, Seams: &ProcSeams{
		ReadFile: func(string) ([]byte, error) { t.Error("stat was read through ReadFile"); return nil, errors.New("no") },
		ReadN:    func(p string, n int) ([]byte, error) { asked = n; return readN(p, n) },
	}}
	if err := os.WriteFile(filepath.Join(pid, "stat"), []byte("4242 (claude) S 17 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := q.PPid(4242); err != nil || got != 17 || asked != maxStat+1 {
		t.Errorf("ppid %d %v, bound %d (want %d)", got, err, asked, maxStat+1)
	}
}
