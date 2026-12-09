package mcp

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// A Claude session's working tree is never diffed by the Bridge: the Bridge runs no git (ADR-023 §1.3 / F1). The fixture
// is a VALID git repository (a commit, a changed file, a hostile core.fsmonitor and filter.*.clean and a .gitattributes),
// so a real `git diff` would actually run and fire the fsmonitor hook; the canary proves it did not. A fake git on PATH
// records any invocation, so a PATH lookup is caught too, and the fsmonitor canary catches an absolute-path call
// (/usr/bin/git) that bypasses PATH.
func TestClaudeWorkingTreeDiffRunsNoGit(t *testing.T) {
	root := t.TempDir()
	canary := filepath.Join(root, "canary")
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", root}, args...)...)
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %v %s", args, e, b)
		}
	}
	git("init", "-q")
	git("-c", "user.name=Test", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-q", "-m", "seed")
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "f.txt")
	git("-c", "user.name=Test", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "seed file")
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The hostile hooks are configured only after the fixture's own commits, so the setup itself does not fire them.
	git("config", "core.fsmonitor", "touch "+canary+"; echo")
	git("config", "filter.evil.clean", "touch "+canary+"; cat")
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("f.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// A fake git that records any invocation: after the fix no git runs, so the marker never appears.
	bin := t.TempDir()
	gitRan := filepath.Join(bin, "git-ran")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n: > "+gitRan+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	s, _ := newDashServer(t, []string{claudeGlobal}, nil)
	f := newFakeClaude()
	f.sess = []claudecode.Session{{ID: claudeGlobal, Root: root, Label: "hostile"}}
	s.Claude = f

	src := s.DashboardSource(nil)
	if _, err := src.WorkingTreeDiff(context.Background(), "claudecode", claudeUUID); !errors.Is(err, dashboard.ErrNoGit) {
		t.Fatalf("a Claude working-tree diff must be unavailable (no git), got: %v", err)
	}
	if _, err := os.Stat(canary); !os.IsNotExist(err) {
		t.Fatalf("a hostile core.fsmonitor/filter.*.clean ran on a dashboard GET: %v", err)
	}
	if _, err := os.Stat(gitRan); !os.IsNotExist(err) {
		t.Fatalf("git was executed for a Claude working-tree diff")
	}
}

// A Claude id the dashboard does not list gets ErrNotFound from WorkingTreeDiff (an existence oracle: found versus
// "unavailable"), before any other answer. Dropping the listed-session check (A's mutant C-a) would answer ErrNoGit for
// any id; this test pins the distinction.
func TestClaudeWorkingTreeDiffReturnsNotFoundForAnUnlistedSession(t *testing.T) {
	s, _ := newDashServer(t, []string{claudeGlobal}, nil)
	s.Claude = newFakeClaude()
	src := s.DashboardSource(nil)
	// claudeOther is a well-formed but unlisted Claude id.
	if _, err := src.WorkingTreeDiff(context.Background(), "claudecode", strings.TrimPrefix(claudeOther, "claudecode:")); !errors.Is(err, dashboard.ErrNotFound) {
		t.Fatalf("an unlisted Claude id must be ErrNotFound, got: %v", err)
	}
	// the listed one answers ErrNoGit (the reason the Bridge runs no git), not ErrNotFound.
	if _, err := src.WorkingTreeDiff(context.Background(), "claudecode", claudeUUID); !errors.Is(err, dashboard.ErrNoGit) {
		t.Fatalf("a listed Claude id must be ErrNoGit, got: %v", err)
	}
}

// The dashboard source never imports os/exec: the Bridge runs no subprocess on a dashboard request (ADR-023 §1.3 / F1).
// This is a real import scan (go/parser), not a grep, so a stray os/exec import in any non-test file of internal/mcp
// fails the pin.
func TestMCPSourceImportsNoProcessAPI(t *testing.T) {
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if p == "os/exec" {
				t.Errorf("%s imports os/exec", name)
			}
		}
	}
}
