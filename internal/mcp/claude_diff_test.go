package mcp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// A Claude session's working tree is never diffed by the Bridge: the Bridge runs no git (ADR-023 §1.3 / F1). A root whose
// own .git/config carries a hostile core.fsmonitor and filter.*.clean must not run on a dashboard GET, and no git may be
// executed at all (a fake git on PATH records any call). This is the canary of ADR-023 acceptance step 4.
func TestClaudeWorkingTreeDiffRunsNoGit(t *testing.T) {
	root := t.TempDir()
	canary := filepath.Join(root, "canary")
	gitdir := filepath.Join(root, ".git")
	if err := os.Mkdir(gitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[core]\n\tfsmonitor = touch " + canary + "; echo\n[filter \"evil\"]\n\tclean = touch " + canary + "; cat\n"
	if err := os.WriteFile(filepath.Join(gitdir, "config"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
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
