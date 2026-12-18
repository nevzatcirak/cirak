package claudewire

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ADR-035 slice S3: the production /proc reader.

// The real /proc reader never opens environ (secrets, ADR-021 A1 2.2): the tree below holds an environ file with a sentinel, and every
// path the reader touches is recorded.
func TestOSProcFSNeverTouchesEnviron(t *testing.T) {
	root := t.TempDir()
	pid := filepath.Join(root, "4242")
	if err := os.MkdirAll(pid, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"environ": "SECRET=sentinel\x00", "cmdline": "node\x00/home/u/.local/lib/claude/cli.js\x00", "comm": "claude\n"} {
		if err := os.WriteFile(filepath.Join(pid, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"exe": "/usr/bin/node", "cwd": "/srv/w/wa/repo"} {
		if err := os.Symlink(target, filepath.Join(pid, name)); err != nil {
			t.Fatal(err)
		}
	}
	var touched []string
	p := OSProcFS{Root: root, Seams: &ProcSeams{
		ReadDir:  func(d string) ([]os.DirEntry, error) { touched = append(touched, d); return os.ReadDir(d) },
		Readlink: func(p string) (string, error) { touched = append(touched, p); return os.Readlink(p) },
		ReadFile: func(p string) ([]byte, error) { touched = append(touched, p); return os.ReadFile(p) },
		Stat:     func(p string) (fs.FileInfo, error) { touched = append(touched, p); return os.Stat(p) },
		ReadN: func(p string, n int) ([]byte, error) {
			touched = append(touched, p)
			if n != maxComm+1 {
				t.Errorf("the comm read is bounded to %d bytes, asked for %d", maxComm+1, n)
			}
			return readN(p, n)
		},
	}}
	pids, err := p.PIDs()
	if err != nil || len(pids) != 1 || pids[0] != 4242 {
		t.Fatalf("pids %v %v", pids, err)
	}
	if exe, err := p.Exe(4242); err != nil || exe != "/usr/bin/node" {
		t.Fatalf("exe %q %v", exe, err)
	}
	if cwd, err := p.Cwd(4242); err != nil || cwd != "/srv/w/wa/repo" {
		t.Fatalf("cwd %q %v", cwd, err)
	}
	if args, err := p.Cmdline(4242); err != nil || len(args) != 2 || args[1] != "/home/u/.local/lib/claude/cli.js" {
		t.Fatalf("cmdline %v %v", args, err)
	}
	if _, err := p.Owner(4242); err != nil {
		t.Fatal(err)
	}
	if comm, err := p.Comm(4242); err != nil || comm != "claude" {
		t.Fatalf("comm %q %v, want the name without its newline", comm, err)
	}
	if !slices.Contains(touched, filepath.Join(pid, "comm")) {
		t.Fatalf("comm was not read through the seam: %v", touched)
	}
	for _, tp := range touched {
		if strings.HasSuffix(tp, "/environ") || strings.Contains(tp, "environ") {
			t.Fatalf("the reader touched %s", tp)
		}
	}
	// a non-numeric entry is not a process
	if err := os.MkdirAll(filepath.Join(root, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	if pids, _ := p.PIDs(); len(pids) != 1 {
		t.Fatalf("a non-numeric entry was listed: %v", pids)
	}
}

// D82: the comm read is bounded (the kernel's name is at most 15 bytes) and a missing process is fs.ErrNotExist, so the scan reads it as vanished.
func TestOSProcFSCommIsBoundedAndTrimmed(t *testing.T) {
	root := t.TempDir()
	pid := filepath.Join(root, "77")
	if err := os.MkdirAll(pid, 0o755); err != nil {
		t.Fatal(err)
	}
	p := OSProcFS{Root: root}
	for body, want := range map[string]string{"(sd-pam)\n": "(sd-pam)", "2.1.340\n": "2.1.340", "node": "node"} {
		if err := os.WriteFile(filepath.Join(pid, "comm"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := p.Comm(77); err != nil || got != want {
			t.Errorf("comm of %q: %q %v, want %q", body, got, err, want)
		}
	}
	if err := os.WriteFile(filepath.Join(pid, "comm"), []byte(strings.Repeat("a", 4096)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := p.Comm(77); err != nil || len(got) > maxComm+1 {
		t.Errorf("an oversize comm was read whole: %d bytes %v", len(got), err)
	}
	if _, err := p.Comm(78); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing process: %v, want fs.ErrNotExist", err)
	}
}
