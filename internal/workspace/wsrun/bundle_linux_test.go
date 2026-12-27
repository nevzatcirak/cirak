//go:build linux

package wsrun

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// PUB-1: the bundle command, over a layout-2 work tree (/work/<agent>) made by real git: the agent's repository was cloned from the Bridge's own clone (so it has refs/remotes/origin/*) and
// its branch cirak/<agent> carries the agent's commits.
func agentTree(t *testing.T, agent string, commits int) (work string) {
	t.Helper()
	work = t.TempDir()
	src := filepath.Join(t.TempDir(), "src")
	_ = os.Mkdir(src, 0o755)
	gitIn(t, src, "init", "-q", "-b", "main")
	write(t, filepath.Join(src, "a.txt"), "one\n")
	gitIn(t, src, "add", "-A")
	gitIn(t, src, "commit", "-q", "-m", "first")
	dir := filepath.Join(work, agent)
	if b, err := exec.Command("git", "clone", "-q", "--no-local", src, dir).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, b)
	}
	gitIn(t, dir, "switch", "-q", "-c", "cirak/"+agent)
	for i := 0; i < commits; i++ {
		write(t, filepath.Join(dir, "f"+string(rune('a'+i))+".txt"), "x\n")
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-q", "-m", "work")
	}
	return work
}

func runBundle(t *testing.T, work, agent, base string, max int64) (int, string, string) {
	t.Helper()
	g := needGit(t)
	s := t.TempDir()
	var se bytes.Buffer
	return bundleUnder(work, s, agent, base, max, g, Options{Stderr: &se}), s, se.String()
}

func TestTheBundleHoldsTheOneBranchSinceTheRepositorysOwnRemoteRefs(t *testing.T) {
	w := agentTree(t, "a1", 2)
	code, s, se := runBundle(t, w, "a1", "-", 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	names, _ := os.ReadDir(s)
	if len(names) != 1 || names[0].Name() != BundleFile {
		t.Fatalf("the scratch directory holds %v, want only %s", names, BundleFile)
	}
	out := gitIn(t, w+"/a1", "bundle", "list-heads", filepath.Join(s, BundleFile))
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 1 || !strings.HasSuffix(lines[0], " refs/heads/cirak/a1") {
		t.Errorf("heads: %q", out)
	}
	if v := gitIn(t, w+"/a1", "bundle", "verify", filepath.Join(s, BundleFile)); !strings.Contains(v, "okay") {
		t.Errorf("verify: %q", v)
	}
	// "since the repository's own remote-tracking refs" means a prerequisite: a bundle of the whole history would have none and hide an unrelated history
	if hb, _ := os.ReadFile(filepath.Join(s, BundleFile)); !regexp.MustCompile(`(?m)^-[0-9a-f]{40}`).Match(hb[:min(len(hb), 4096)]) {
		t.Errorf("the bundle has no prerequisite: %q", hb[:min(len(hb), 200)])
	}
	// since an explicit base: one commit only
	base := strings.TrimSpace(gitIn(t, w+"/a1", "rev-parse", "HEAD~1"))
	if code, s2, se := runBundle(t, w, "a1", base, 1<<20); code != 0 {
		t.Fatalf("with a base: exit %d: %s", code, se)
	} else if out := gitIn(t, w+"/a1", "bundle", "verify", filepath.Join(s2, BundleFile)); !strings.Contains(out, base[:7]) && !strings.Contains(out, "requires") {
		t.Errorf("the bundle should require the base: %q", out)
	}
}

func TestTheBundleRefusesWithItsOwnCodes(t *testing.T) {
	w := agentTree(t, "a1", 1)
	head := strings.TrimSpace(gitIn(t, w+"/a1", "rev-parse", "HEAD"))
	for _, c := range []struct {
		name  string
		agent string
		base  string
		max   int64
		want  int
	}{
		{"nothing since the tip", "a1", head, 1 << 20, ExitBundleNothingNew},
		{"no such agent", "a2", "-", 1 << 20, ExitBundleNoRepo},
		{"over its bound", "a1", "-", 10, ExitExportOverBound},
		{"a base the repository does not have (a workspace made again)", "a1", strings.Repeat("a", 40), 1 << 20, ExitBundleBadBase},
	} {
		if code, s, se := runBundle(t, w, c.agent, c.base, c.max); code != c.want {
			t.Errorf("%s: exit %d, want %d: %s", c.name, code, c.want, se)
		} else if names, _ := os.ReadDir(s); c.want != 0 && len(names) > 1 {
			t.Errorf("%s: %d files left", c.name, len(names))
		}
	}
	gitIn(t, w+"/a1", "branch", "-m", "cirak/a1", "other")
	if code, _, se := runBundle(t, w, "a1", "-", 1<<20); code != ExitBundleNoBranch {
		t.Errorf("no branch: exit %d: %s", code, se)
	}
	// a layout-1 work tree (the repository at /work itself) has no repository for an agent
	one := workTree(t)
	if code, _, se := runBundle(t, one, "a1", "-", 1<<20); code != ExitBundleNoRepo {
		t.Errorf("layout 1: exit %d: %s", code, se)
	}
}

func TestTheBundleCommandLineIsClosed(t *testing.T) {
	for _, argv := range [][]string{
		{"bundle"}, {"bundle", "a1", "-"}, {"bundle", "A1", "-", "100"}, {"bundle", "a1/../x", "-", "100"}, {"bundle", "a1", "main", "100"},
		{"bundle", "a1", strings.Repeat("g", 40), "100"}, {"bundle", "a1", "-", "0"}, {"bundle", "a1", "-", "-5"}, {"bundle", "a1", "-", "01"}, {"bundle", "a1", "-", "x"},
	} {
		var se bytes.Buffer
		if code := bundle(argv, Options{Stderr: &se}); code != 125 {
			t.Errorf("%v: exit %d, want 125", argv, code)
		}
	}
}

// a repository whose configuration names a program: the bundle never runs it, and an old git is refused as the export refuses it
func TestTheBundleRunsNothingTheRepositoryNamesAndRefusesAGitThatIgnoresTheOverrides(t *testing.T) {
	w := agentTree(t, "a1", 1)
	ran := filepath.Join(t.TempDir(), "RAN")
	script := filepath.Join(t.TempDir(), "x.sh")
	write(t, script, "#!/bin/sh\necho ran >> "+ran+"\ncat\n")
	_ = os.Chmod(script, 0o755)
	f, _ := os.OpenFile(filepath.Join(w, "a1", ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("\n[filter \"x\"]\n\tclean = " + script + "\n[core]\n\tfsmonitor = " + script + "\n\thooksPath = /tmp\n")
	_ = f.Close()
	write(t, filepath.Join(w, "a1", ".gitattributes"), "*.txt filter=x\n")
	if code, _, se := runBundle(t, w, "a1", "-", 1<<20); code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a program the repository names ran")
	}
	var se bytes.Buffer
	if code := bundleUnder(w, t.TempDir(), "a1", "-", 1<<20, oldGit(t), Options{Stderr: &se}); code != ExitExportGitIgnoresOverrides {
		t.Errorf("an old git: exit %d: %s", code, se.String())
	}
}

// FIX-W25 place 4: the work tree of a layout-1 workspace (the repository is /work itself) is told by its own exit code, so the Bridge can say what it is and not "no such agent".
func TestALayoutOneWorkTreeHasItsOwnExitCode(t *testing.T) {
	one := workTree(t)
	for _, c := range []struct {
		agent string
		want  int
	}{{"main", ExitBundleLayoutOne}, {"a1", ExitBundleNoRepo}} { // only the one agent of layout 1, main, has its repository at /work
		if code, _, se := runBundle(t, one, c.agent, "-", 1<<20); code != c.want {
			t.Errorf("agent %s: exit %d, want %d: %s", c.agent, code, c.want, se)
		}
	}
	two := agentTree(t, "a1", 1) // a layout-2 tree has no repository at /work
	if code, _, se := runBundle(t, two, "main", "-", 1<<20); code != ExitBundleNoRepo {
		t.Errorf("layout 2 without a main: exit %d, want %d: %s", code, ExitBundleNoRepo, se)
	}
}
