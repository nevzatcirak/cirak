//go:build linux

package wsrun

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// BRANCH-CATCH-UP (D220): the catchup command over a layout-2 work tree made by real git. The "GitHub" side is a second clone of the agent's repository where a person committed on the branch; the Bridge's
// bundle last..tip is made from it.
type catchRig struct {
	t               *testing.T
	work, agent     string
	last, tip       string
	scratch, branch string
}

func newCatchRig(t *testing.T, personCommits int) *catchRig {
	t.Helper()
	return newCatchRigAdding(t, personCommits)
}

// newCatchRigAdding is newCatchRig whose last person commit also adds the given paths (their folders are made).
func newCatchRigAdding(t *testing.T, personCommits int, adds ...string) *catchRig {
	t.Helper()
	needGit(t)
	r := &catchRig{t: t, agent: "a1", branch: "feat/cirak-w1"}
	r.work = agentTree(t, "a1", 1)
	dir := filepath.Join(r.work, "a1")
	r.last = strings.TrimSpace(gitIn(t, dir, "rev-parse", "HEAD"))
	// the person's side: a clone at <last> that gets commits
	person := filepath.Join(t.TempDir(), "p")
	gitIn(t, dir, "clone", "-q", "--no-local", dir, person)
	for i := 0; i < personCommits; i++ {
		write(t, filepath.Join(person, "person"+string(rune('a'+i))+".txt"), "p\n")
		if i == personCommits-1 {
			for _, a := range adds {
				write(t, filepath.Join(person, a), "p\n")
			}
		}
		gitIn(t, person, "add", "-A")
		gitIn(t, person, "commit", "-q", "-m", "by a person")
	}
	r.tip = strings.TrimSpace(gitIn(t, person, "rev-parse", "HEAD"))
	r.scratch = t.TempDir()
	gitIn(t, person, "update-ref", "refs/heads/catchup", r.tip)
	gitIn(t, person, "bundle", "create", filepath.Join(r.scratch, BundleFile), "refs/heads/catchup", "^"+r.last)
	return r
}

func (r *catchRig) run(argv ...string) (int, string) {
	var se bytes.Buffer
	code := catchUpUnder(r.work, r.scratch, r.agent, r.branch, r.last, r.tip, needGit(r.t), Options{Stderr: &se})
	_ = argv
	return code, se.String()
}

func (r *catchRig) dir() string { return filepath.Join(r.work, r.agent) }

func TestCatchUpMovesAnUntouchedBranchForwardAndNamesTheRemoteRef(t *testing.T) {
	r := newCatchRig(t, 2)
	if code, se := r.run(); code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if got := strings.TrimSpace(gitIn(t, r.dir(), "rev-parse", "refs/heads/cirak/a1")); got != r.tip {
		t.Errorf("the branch is at %s, want %s", got, r.tip)
	}
	if got := strings.TrimSpace(gitIn(t, r.dir(), "rev-parse", "refs/remotes/github/"+r.branch)); got != r.tip {
		t.Errorf("the remote-tracking ref is at %s", got)
	}
	if _, err := os.Stat(filepath.Join(r.dir(), "persona.txt")); err != nil {
		t.Errorf("the working tree did not follow: %v", err)
	}
}

func TestCatchUpWithCommitsOfTheAgentsOwnOnlyAddsTheRef(t *testing.T) {
	r := newCatchRig(t, 1)
	write(t, filepath.Join(r.dir(), "mine.txt"), "m\n")
	gitIn(t, r.dir(), "add", "-A")
	gitIn(t, r.dir(), "commit", "-q", "-m", "mine")
	mine := strings.TrimSpace(gitIn(t, r.dir(), "rev-parse", "HEAD"))
	if code, se := r.run(); code != ExitCatchUpOwn {
		t.Fatalf("exit %d, want %d: %s", code, ExitCatchUpOwn, se)
	}
	if got := strings.TrimSpace(gitIn(t, r.dir(), "rev-parse", "HEAD")); got != mine {
		t.Errorf("the agent's branch moved to %s", got)
	}
	if got := strings.TrimSpace(gitIn(t, r.dir(), "rev-parse", "refs/remotes/github/"+r.branch)); got != r.tip {
		t.Errorf("the ref is %s", got)
	}
}

func TestCatchUpWithADirtyTreeTouchesNothingButTheRef(t *testing.T) {
	for name, dirty := range map[string]func(dir string){
		"modified":  func(d string) { write(t, filepath.Join(d, "a.txt"), "changed\n") },
		"untracked": func(d string) { write(t, filepath.Join(d, "new.txt"), "n\n") },
	} {
		r := newCatchRig(t, 1)
		dirty(r.dir())
		if code, se := r.run(); code != ExitCatchUpDirty {
			t.Fatalf("%s: exit %d, want %d: %s", name, code, ExitCatchUpDirty, se)
		}
		if got := strings.TrimSpace(gitIn(t, r.dir(), "rev-parse", "HEAD")); got != r.last {
			t.Errorf("%s: the branch moved to %s", name, got)
		}
	}
}

func TestCatchUpRunsNoProgramOfTheRepositorysConfiguration(t *testing.T) {
	r := newCatchRig(t, 1)
	mark := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "p.sh")
	write(t, script, "#!/bin/sh\necho x >> "+mark+"\ncat\n")
	_ = os.Chmod(script, 0o755)
	gitIn(t, r.dir(), "config", "filter.p.smudge", script)
	gitIn(t, r.dir(), "config", "filter.p.clean", script)
	gitIn(t, r.dir(), "config", "core.hooksPath", filepath.Dir(script))
	for _, h := range []string{"post-merge", "post-checkout", "reference-transaction"} {
		write(t, filepath.Join(filepath.Dir(script), h), "#!/bin/sh\necho x >> "+mark+"\n")
		_ = os.Chmod(filepath.Join(filepath.Dir(script), h), 0o755)
	}
	write(t, filepath.Join(r.dir(), ".git", "info", "attributes"), "*.txt filter=p\n")
	if code, se := r.run(); code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("a program of the repository's configuration ran")
	}
}

func TestCatchUpRefusesABundleThatIsNotTheOneNamed(t *testing.T) {
	r := newCatchRig(t, 1)
	other := strings.Repeat("a", 40)
	for name, mod := range map[string]func(){
		"another tip":                 func() { r.tip = other },
		"a base the repository lacks": func() { r.last = other },
	} {
		rr := *r
		mod()
		code, _ := r.run()
		if code == 0 || code == ExitCatchUpOwn || code == ExitCatchUpDirty {
			t.Errorf("%s: exit %d", name, code)
		}
		*r = rr
	}
	// two files in the scratch directory
	write(t, filepath.Join(r.scratch, "extra"), "x")
	if code, _ := r.run(); code != ExitCatchUpBadBundle {
		t.Errorf("an extra file: exit %d", code)
	}
}

func TestCatchUpTakesOnlyItsExactCommandLine(t *testing.T) {
	var se bytes.Buffer
	good := []string{CatchUpCommand, "a1", "feat/cirak-w1", strings.Repeat("a", 40), strings.Repeat("b", 40)}
	for _, bad := range [][]string{
		good[:4],
		{CatchUpCommand, "A1", good[2], good[3], good[4]},
		{CatchUpCommand, "a1", "../x/y", good[3], good[4]},
		{CatchUpCommand, "a1", "a/../b", good[3], good[4]},
		{CatchUpCommand, "a1", "-x/y", good[3], good[4]},
		{CatchUpCommand, "a1", good[2], "zz", good[4]},
		{CatchUpCommand, "a1", good[2], good[3], good[3]},
	} {
		if code := catchUp(bad, Options{Stderr: &se}); code != 125 {
			t.Errorf("%v: exit %d, want 125", bad, code)
		}
	}
}

// The bundle's one head is the tip the Bridge named, and the tip follows the last published commit: a bundle that names a commit the repository already has (the agent's own, or one of another
// line) is not taken for the person's commits.
func TestCatchUpRefusesATipThatIsNotTheBundlesHeadOrDoesNotFollowTheLastCommit(t *testing.T) {
	r := newCatchRig(t, 1)
	write(t, filepath.Join(r.dir(), "mine.txt"), "m\n")
	gitIn(t, r.dir(), "add", "-A")
	gitIn(t, r.dir(), "commit", "-q", "-m", "mine")
	mine := strings.TrimSpace(gitIn(t, r.dir(), "rev-parse", "HEAD"))
	r.tip = mine // the bundle holds the person's commit; the Bridge names one of the agent's own
	if code, se := r.run(); code != ExitCatchUpBadBundle {
		t.Fatalf("a tip that is not the bundle's head: exit %d: %s", code, se)
	}
	if _, err := os.Stat(filepath.Join(r.dir(), ".git", "refs", "remotes", "github")); err == nil {
		t.Error("a ref was made for a bundle that was refused")
	}

	// a tip of another line: made from the root commit, it does not follow the last published commit
	r2 := newCatchRig(t, 0+1)
	person := filepath.Join(t.TempDir(), "p")
	gitIn(t, r2.dir(), "clone", "-q", "--no-local", r2.dir(), person)
	gitIn(t, person, "reset", "-q", "--hard", "HEAD~1")
	write(t, filepath.Join(person, "other.txt"), "o\n")
	gitIn(t, person, "add", "-A")
	gitIn(t, person, "commit", "-q", "-m", "another line")
	r2.tip = strings.TrimSpace(gitIn(t, person, "rev-parse", "HEAD"))
	_ = os.Remove(filepath.Join(r2.scratch, BundleFile))
	gitIn(t, person, "update-ref", "refs/heads/catchup", r2.tip)
	gitIn(t, person, "bundle", "create", filepath.Join(r2.scratch, BundleFile), "refs/heads/catchup", "--not", "--remotes=origin")
	if code, se := r2.run(); code != ExitCatchUpBadBundle {
		t.Fatalf("a tip of another line: exit %d: %s", code, se)
	}
	if got := strings.TrimSpace(gitIn(t, r2.dir(), "rev-parse", "HEAD")); got != r2.last {
		t.Errorf("the branch moved to %s", got)
	}
}

// HEAD must be the agent's branch: a clean tree on another branch (which may sit on the same commit) is not moved under the agent.
func TestCatchUpDoesNotMoveABranchThatIsNotCheckedOut(t *testing.T) {
	r := newCatchRig(t, 1)
	gitIn(t, r.dir(), "switch", "-q", "-c", "elsewhere")
	if code, se := r.run(); code != ExitCatchUpDirty {
		t.Fatalf("exit %d, want %d: %s", code, ExitCatchUpDirty, se)
	}
	for _, b := range []string{"elsewhere", "cirak/a1"} {
		if got := strings.TrimSpace(gitIn(t, r.dir(), "rev-parse", "refs/heads/"+b)); got != r.last {
			t.Errorf("%s moved to %s", b, got)
		}
	}
}

// FIX-2853 P2-1 (#2861): git treats an ignored untracked file as expendable and a fast-forward overwrites it, so a person's commit that adds a path the agent holds as an IGNORED file
// would destroy the agent's unsaved file while `status` says "clean". The answer is "waits", the file stays, the branch does not move.
func TestCatchUpWaitsWhenACommitAddsAPathTheAgentHoldsAsAnIgnoredFile(t *testing.T) {
	const mine = "THE AGENT'S UNSAVED NOTES\n"
	for name, c := range map[string]struct{ ignore, path string }{
		"info/exclude": {".git/info/exclude", "persona.txt"},
	} {
		r := newCatchRig(t, 1)
		write(t, filepath.Join(r.dir(), c.ignore), "*.txt.mine\n"+c.path+"\n")
		write(t, filepath.Join(r.dir(), c.path), mine)
		if code, se := r.run(); code != ExitCatchUpDirty {
			t.Fatalf("%s: exit %d, want %d: %s", name, code, ExitCatchUpDirty, se)
		}
		if b, _ := os.ReadFile(filepath.Join(r.dir(), c.path)); string(b) != mine {
			t.Errorf("%s: the agent's ignored file now holds %q", name, b)
		}
		if got := strings.TrimSpace(gitIn(t, r.dir(), "rev-parse", "HEAD")); got != r.last {
			t.Errorf("%s: the branch moved to %s", name, got)
		}
	}
	// an ignored file that no incoming commit touches does not make the catch-up wait
	r := newCatchRig(t, 1)
	write(t, filepath.Join(r.dir(), ".git/info/exclude"), "scratch.log\n")
	write(t, filepath.Join(r.dir(), "scratch.log"), "x\n")
	if code, se := r.run(); code != 0 {
		t.Fatalf("an unrelated ignored file: exit %d: %s", code, se)
	}
	if _, err := os.Stat(filepath.Join(r.dir(), "scratch.log")); err != nil {
		t.Errorf("the unrelated ignored file is gone: %v", err)
	}
}

// FIX-2853-2 (D's P2-1 in #2907): the agent's ignored file or link at a FOLDER of an added path waits too (a fast-forward would replace it by a directory), whatever the depth.
func TestCatchUpWaitsWhenAFolderOfAnAddedPathIsAFileOrALinkOfTheAgent(t *testing.T) {
	const mine = "THE AGENT'S UNSAVED NOTES\n"
	for name, c := range map[string]struct {
		add  string
		make func(t *testing.T, dir string)
		keep string
	}{
		"file where a folder comes": {"docs/x.txt", func(t *testing.T, d string) { write(t, filepath.Join(d, "docs"), mine) }, "docs"},
		"file two levels up":        {"docs/a/b/x.txt", func(t *testing.T, d string) { write(t, filepath.Join(d, "docs"), mine) }, "docs"},
		"file in the middle of the path": {"docs/a/b/x.txt", func(t *testing.T, d string) {
			os.MkdirAll(filepath.Join(d, "docs"), 0o755)
			write(t, filepath.Join(d, "docs/a"), mine)
		}, "docs/a"},
		"link to a folder where a folder comes": {"docs/x.txt", func(t *testing.T, d string) {
			os.MkdirAll(filepath.Join(d, "real"), 0o755)
			write(t, filepath.Join(d, "real/keep.txt"), mine)
			os.Symlink("real", filepath.Join(d, "docs"))
		}, "real/keep.txt"},
		"a folder of the agent where a file comes": {"docs", func(t *testing.T, d string) {
			os.MkdirAll(filepath.Join(d, "docs"), 0o755)
			write(t, filepath.Join(d, "docs/keep.txt"), mine)
		}, "docs/keep.txt"},
		"a folder that cannot be looked into": {"docs/x.txt", func(t *testing.T, d string) {
			os.MkdirAll(filepath.Join(d, "docs"), 0o755)
			write(t, filepath.Join(d, "keep.txt"), mine)
			os.Chmod(filepath.Join(d, "docs"), 0)
			t.Cleanup(func() { os.Chmod(filepath.Join(d, "docs"), 0o755) })
		}, "keep.txt"},
		"link where a folder comes": {"docs/x.txt", func(t *testing.T, d string) {
			os.Symlink("notes.txt", filepath.Join(d, "docs"))
			write(t, filepath.Join(d, "notes.txt"), mine)
		}, "notes.txt"},
	} {
		r := newCatchRigAdding(t, 1, c.add)
		d := r.dir()
		write(t, filepath.Join(d, ".git/info/exclude"), "docs\nnotes.txt\nreal\nkeep.txt\n")
		c.make(t, d)
		if code, se := r.run(); code != ExitCatchUpDirty {
			t.Fatalf("%s: exit %d, want %d: %s", name, code, ExitCatchUpDirty, se)
		} else if !strings.Contains(se, "is where a new file") { // the check named it, not the merge that failed after it
			t.Errorf("%s: waited for another reason: %s", name, se)
		}
		if b, _ := os.ReadFile(filepath.Join(d, c.keep)); string(b) != mine {
			t.Errorf("%s: the agent's file now holds %q", name, b)
		}
		if got := strings.TrimSpace(gitIn(t, d, "rev-parse", "HEAD")); got != r.last {
			t.Errorf("%s: the branch moved to %s", name, got)
		}
	}
	// a real folder in the way, and a folder that does not exist yet, do not make it wait
	r := newCatchRigAdding(t, 1, "docs/x.txt", "new/deep/y.txt")
	os.MkdirAll(filepath.Join(r.dir(), "docs"), 0o755)
	write(t, filepath.Join(r.dir(), ".git/info/exclude"), "docs/other.log\n")
	write(t, filepath.Join(r.dir(), "docs/other.log"), "o\n")
	if code, se := r.run(); code != 0 {
		t.Fatalf("a folder that is a folder: exit %d: %s", code, se)
	}
}
