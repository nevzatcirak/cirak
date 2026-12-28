//go:build linux

package wsrun

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// AGENT-ARCHIVE (ADR-022 A2 6, task #2264): `export <max> <agent>` exports the one agent's repository, with everything that is not yet anywhere else (commits on its branch, tracked
// changes, untracked files, stashes counted), and nothing of a neighbour's.
func TestTheExportOfOneAgentHoldsAllOfItsWorkAndNoNeighbours(t *testing.T) {
	w := agentTree(t, "a1", 2)
	nb := agentTree(t, "a2", 1)
	if err := os.Rename(filepath.Join(nb, "a2"), filepath.Join(w, "a2")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w, "a1", "a.txt"), "changed\n")     // tracked, not committed
	write(t, filepath.Join(w, "a1", "new.txt"), "untracked\n") // untracked
	gitIn(t, filepath.Join(w, "a1"), "stash", "list")
	g := needGit(t)
	s := t.TempDir()
	var se bytes.Buffer
	if code := exportAgentUnder(w, s, "a1", 1<<20, g, Options{Stderr: &se}); code != 0 {
		t.Fatalf("exit %d: %s", code, se.String())
	}
	got := map[string]bool{}
	ents, _ := os.ReadDir(s)
	for _, e := range ents {
		got[e.Name()] = true
	}
	for _, n := range []string{"a1." + ExportBundle, "a1." + ExportDiff, "a1." + ExportUntracked, ExportStashes, ExportRepos} {
		if !got[n] {
			t.Errorf("no %s: %v", n, got)
		}
	}
	for n := range got {
		if strings.HasPrefix(n, "a2.") {
			t.Errorf("a neighbour's file %s", n)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(s, ExportRepos)); string(b) != "a1\n" {
		t.Errorf("repos = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(s, "a1."+ExportDiff)); !strings.Contains(string(b), "+changed") {
		t.Errorf("the diff lacks the change: %q", b)
	}
	if h := tarNames(t, filepath.Join(s, "a1."+ExportUntracked)); h["new.txt"] == nil {
		t.Errorf("the untracked file is not kept: %v", h)
	}
	heads := gitIn(t, filepath.Join(w, "a1"), "bundle", "list-heads", filepath.Join(s, "a1."+ExportBundle))
	if !strings.Contains(heads, "refs/heads/cirak/a1") {
		t.Errorf("the bundle lacks the agent's branch: %q", heads)
	}
}

// A layout-1 work tree and a missing repository write nothing and say which; a command line of another shape is refused before anything is touched.
func TestTheExportOfOneAgentRefusesWhatIsNotAnAgentsRepository(t *testing.T) {
	g := needGit(t)
	one := t.TempDir()
	gitIn(t, one, "init", "-q")
	for name, c := range map[string]struct {
		work, agent string
		want        int
	}{
		"layout 1":      {one, "main", ExitBundleLayoutOne},
		"no such agent": {agentTree(t, "a1", 1), "a9", ExitBundleNoRepo},
	} {
		s := t.TempDir()
		if code := exportAgentUnder(c.work, s, c.agent, 1<<20, g, Options{}); code != c.want {
			t.Errorf("%s: exit %d, want %d", name, code, c.want)
		}
		if ents, _ := os.ReadDir(s); len(ents) != 0 {
			t.Errorf("%s: wrote %v", name, ents)
		}
	}
	plain := agentTree(t, "a1", 1)
	if err := os.RemoveAll(filepath.Join(plain, "a1", ".git")); err != nil {
		t.Fatal(err)
	}
	if code := exportAgentUnder(plain, t.TempDir(), "a1", 1<<20, g, Options{}); code != ExitBundleNoRepo {
		t.Errorf("a directory without a repository: exit %d", code)
	}
	if err := os.WriteFile(filepath.Join(plain, "a1", ".git"), []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := exportAgentUnder(plain, t.TempDir(), "a1", 1<<20, g, Options{}); code != ExitBundleNoRepo {
		t.Errorf("a .git that is a file (a repository elsewhere): exit %d", code)
	}
	for _, argv := range [][]string{
		{ExportCommand, "100", "A1"},
		{ExportCommand, "100", "../a1"},
		{ExportCommand, "100", "a1", "x"},
		{ExportCommand, "100", ""},
	} {
		if code := export(argv, Options{}); code != 125 {
			t.Errorf("%q: exit %d, want 125", argv, code)
		}
	}
}
