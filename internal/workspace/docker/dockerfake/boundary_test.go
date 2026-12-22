package dockerfake

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// WIRE-1c (task #1544): the fake Docker daemon is a test helper. It must never be reachable from production code: no non-test Go file imports it, and no binary of the
// repository (every `./cmd/...` main package, with or without the live tag) has it among its dependencies.

const fakePath = "internal/workspace/docker/dockerfake"

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("the repository root is not %s: %v", root, err)
	}
	return root
}

func TestNoNonTestFileImportsTheFakeDaemon(t *testing.T) {
	root := repoRoot(t)
	var hits []string
	seen := 0
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if n := info.Name(); n == ".git" || n == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		if rel, _ := filepath.Rel(root, filepath.Dir(p)); filepath.ToSlash(rel) == fakePath {
			return nil // the package's own files
		}
		seen++
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), `cirak/`+fakePath+`"`) {
			rel, _ := filepath.Rel(root, p)
			hits = append(hits, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 100 {
		t.Fatalf("only %d non-test Go files were looked at: the walk is not finding the repository", seen)
	}
	if len(hits) != 0 {
		t.Fatalf("production code imports the fake Docker daemon: %v", hits)
	}
}

func TestNoBinaryOfTheRepositoryHasTheFakeDaemonAmongItsDependencies(t *testing.T) {
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if _, err := os.Stat(goBin); err != nil {
		if goBin, err = exec.LookPath("go"); err != nil {
			t.Fatalf("no go tool to list the dependencies with: %v", err)
		}
	}
	root := repoRoot(t)
	for _, tags := range []string{"", "live"} {
		args := []string{"list", "-deps", "-f", "{{.ImportPath}}", "./cmd/..."}
		if tags != "" {
			args = append([]string{"list", "-tags", tags}, args[1:]...)
		}
		cmd := exec.Command(goBin, args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
		deps := strings.Split(strings.TrimSpace(string(out)), "\n")
		var own int
		for _, d := range deps {
			if strings.HasSuffix(d, "/"+fakePath) {
				t.Errorf("tags %q: a binary of the repository depends on the fake Docker daemon (%s)", tags, d)
			}
			if strings.HasPrefix(d, "github.com/nevzatcirak/cirak/cmd/") {
				own++
			}
		}
		if own < 3 {
			t.Errorf("tags %q: only %d packages of cmd/ were listed: the command lists nothing useful", tags, own)
		}
	}
}
