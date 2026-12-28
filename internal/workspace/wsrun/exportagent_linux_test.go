//go:build linux

package wsrun

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

// FIX-2270 (P1-1 of #2273): the recheck before an agent's removal is the same export run again. Over a tree that did not change it writes the same refs, diff, untracked files and
// stash count, byte for byte; any work written after the first export (a new file, a change, a commit, a stash) makes one of them differ. This is the reviewer's probe, with real git.
func TestTheExportOfOneAgentIsTheSameUntilItsWorkChanges(t *testing.T) {
	g := needGit(t)
	w := agentTree(t, "a1", 1)
	dir := filepath.Join(w, "a1")
	write(t, filepath.Join(dir, "a.txt"), "changed\n")
	write(t, filepath.Join(dir, "new.txt"), "untracked\n")
	files := []string{"a1." + ExportRefs, "a1." + ExportDiff, "a1." + ExportUntracked, ExportStashes}
	snap := func() map[string]string {
		t.Helper()
		s := t.TempDir()
		var se bytes.Buffer
		if code := exportAgentUnder(w, s, "a1", 1<<20, g, Options{Stderr: &se}); code != 0 {
			t.Fatalf("exit %d: %s", code, se.String())
		}
		out := map[string]string{}
		for _, n := range files {
			b, err := os.ReadFile(filepath.Join(s, n))
			if err != nil {
				t.Fatalf("%s: %v", n, err)
			}
			out[n] = string(b)
		}
		return out
	}
	first := snap()
	if !strings.Contains(first["a1."+ExportRefs], " HEAD\n") || !strings.Contains(first["a1."+ExportRefs], " refs/heads/cirak/a1\n") {
		t.Fatalf("refs = %q", first["a1."+ExportRefs])
	}
	if again := snap(); !reflect.DeepEqual(first, again) {
		t.Fatal("two exports of a tree that did not change differ")
	}
	for name, change := range map[string]func(){
		"a new untracked file":          func() { write(t, filepath.Join(dir, "later.txt"), "x\n") },
		"a change of a tracked file":    func() { write(t, filepath.Join(dir, "a.txt"), "changed again\n") },
		"a change of an untracked file": func() { write(t, filepath.Join(dir, "new.txt"), "untracked, later\n") },
		"a commit": func() {
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "later")
		},
		"a commit on a detached HEAD": func() {
			gitIn(t, dir, "checkout", "-q", "--detach")
			write(t, filepath.Join(dir, "d.txt"), "d\n")
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "detached")
		},
		"a stash": func() {
			write(t, filepath.Join(dir, "a.txt"), "to stash\n")
			gitIn(t, dir, "stash", "-q")
		},
	} {
		before := snap()
		change()
		if after := snap(); reflect.DeepEqual(before, after) {
			t.Errorf("%s: the export did not change", name)
		}
	}
}

// FIX-2270 (P2-1 of #2273): a repository of its own anywhere below the agent's top (a nested clone, a linked worktree's .git file) refuses the export, whose git never looks inside one.
func TestTheExportOfOneAgentRefusesANestedRepository(t *testing.T) {
	g := needGit(t)
	for name, make := range map[string]func(dir string){
		"a nested clone": func(dir string) { gitIn(t, mkdir(t, filepath.Join(dir, "vendor", "lib")), "init", "-q") },
		"a .git file":    func(dir string) { write(t, filepath.Join(mkdir(t, filepath.Join(dir, "wt")), ".git"), "gitdir: /x\n") },
		"an ignored nested one": func(dir string) {
			write(t, filepath.Join(dir, ".gitignore"), "deps/\n")
			gitIn(t, mkdir(t, filepath.Join(dir, "deps", "x")), "init", "-q")
		},
	} {
		w := agentTree(t, "a1", 1)
		make(filepath.Join(w, "a1"))
		s := t.TempDir()
		if code := exportAgentUnder(w, s, "a1", 1<<20, g, Options{}); code != ExitAgentNested {
			t.Errorf("%s: exit %d, want %d", name, code, ExitAgentNested)
		}
		if ents, _ := os.ReadDir(s); len(ents) != 0 {
			t.Errorf("%s: wrote %v", name, ents)
		}
	}
	root, err := os.OpenRoot(agentTree(t, "a1", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := nestedRepo(root, "a1", 3); !errors.Is(err, errExportOver) {
		t.Errorf("a tree past the bound: %v", err)
	}
	if found, err := nestedRepo(root, "a1", maxNestedWalk); err != nil || found {
		t.Errorf("the agent's own .git counted as nested: %v %v", found, err)
	}
}

func mkdir(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}
