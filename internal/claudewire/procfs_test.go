package claudewire

import (
	"io/fs"
	"os"
	"path/filepath"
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
	for name, body := range map[string]string{"environ": "SECRET=sentinel\x00", "cmdline": "node\x00/home/u/.local/lib/claude/cli.js\x00"} {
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
