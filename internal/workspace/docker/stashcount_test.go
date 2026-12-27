package docker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

func stashProvider(t *testing.T) (*Provider, string) {
	t.Helper()
	dir := t.TempDir()
	return &Provider{cfg: Config{StateDir: dir}}, dir
}

func putLog(t *testing.T, repo string, lines int) {
	t.Helper()
	p := filepath.Join(repo, ".git", "logs", "refs")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "stash"), []byte(strings.Repeat("a b c\n", lines)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTheStashCountIsTheLinesOfGitsStashLogOfEachRepository(t *testing.T) {
	p, dir := stashProvider(t)
	w := filepath.Join(dir, string(wsA), "work")
	putLog(t, w, 2) // layout 1
	if n, ok := p.StashCount(wsA); !ok || n != 2 {
		t.Errorf("layout 1: %d %v", n, ok)
	}
	p, dir = stashProvider(t) // layout 2: two agents, one with 3 stashes, one with none, a directory that is not a repository
	w = filepath.Join(dir, string(wsA), "work")
	putLog(t, filepath.Join(w, "main"), 3)
	if err := os.MkdirAll(filepath.Join(w, "second", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(w, "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	if n, ok := p.StashCount(wsA); !ok || n != 3 {
		t.Errorf("layout 2: %d %v", n, ok)
	}
	if _, ok := p.StashCount("ws_../x"); ok {
		t.Error("an ID of another shape was read")
	}
	if _, ok := p.StashCount(wsB); ok {
		t.Error("a workspace with no directory was counted")
	}
}

func TestTheStashCountNeverFollowsALinkNorReadsAHugeFile(t *testing.T) {
	p, dir := stashProvider(t)
	w := filepath.Join(dir, string(workspace.ID(wsA)), "work")
	secret := filepath.Join(t.TempDir(), "stash")
	_ = os.WriteFile(secret, []byte("x\ny\n"), 0o644)
	if err := os.MkdirAll(filepath.Join(w, ".git", "logs", "refs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(w, ".git", "logs", "refs", "stash")); err != nil {
		t.Fatal(err)
	}
	if n, ok := p.StashCount(wsA); ok || n != 0 {
		t.Errorf("a link was followed: %d %v", n, ok)
	}
	p, dir = stashProvider(t)
	w = filepath.Join(dir, string(wsA), "work")
	putLog(t, w, 1)
	if err := os.WriteFile(filepath.Join(w, ".git", "logs", "refs", "stash"), make([]byte, stashLogMax+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.StashCount(wsA); ok {
		t.Error("a file over the bound was read")
	}
}
