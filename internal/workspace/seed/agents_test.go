//go:build linux

package seed

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// SHARE-1 (task #2012, ADR-022 A2 slice 3): layout 2 puts each agent's repository at work/<agent>; the first agent is `main`, made by the seed; the next ones by AddAgent, which
// clones into a stage directory the container never sees, makes `cirak/<agent>` without a checkout, gives the tree to the container's user and moves it in with RENAME_NOREPLACE.

func (r *rig) layout2() Request {
	q := r.req()
	q.Agent = "main"
	return q
}

func (r *rig) agentReq(agent string) AgentRequest {
	return AgentRequest{Dir: r.ws, Source: r.source, Remote: testRemote, ContainerUID: cuid, Agent: agent, Space: func() error { return nil }}
}

func gitOut(t *testing.T, repo string, args ...string) string {
	t.Helper()
	return gitIn(t, repo, args...)
}

func TestLayout2SeedsTheFirstAgentAsWorkMainWithItsBranchAndTheLayoutIsRecorded(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if n := names(t, r.work); len(n) != 1 || n[0] != "main" {
		t.Fatalf("work/ holds %v, want only main", n)
	}
	if got := gitOut(t, filepath.Join(r.work, "main"), "symbolic-ref", "HEAD"); got != "refs/heads/cirak/main" {
		t.Errorf("HEAD is %q", got)
	}
	if got := gitOut(t, filepath.Join(r.work, "main"), "rev-parse", "--verify", "refs/heads/cirak/main"); len(got) != 40 {
		t.Errorf("the branch cirak/main does not exist: %q", got)
	}
	if got := gitOut(t, filepath.Join(r.work, "main"), "remote", "get-url", "origin"); got != testRemote.URL() {
		t.Errorf("origin %q", got)
	}
	if l, err := Layout(r.ws); err != nil || l != 2 {
		t.Errorf("layout %d %v, want 2", l, err)
	}
	if ag, err := Agents(r.ws); err != nil || len(ag) != 1 || ag[0] != "main" {
		t.Errorf("agents %v %v", ag, err)
	}
	if _, err := os.Stat(filepath.Join(r.work, "main", "README.md")); err != nil {
		t.Errorf("the tree is not checked out: %v", err)
	}
}

func TestALayout1SeedStaysLayout1AndOldLayoutFileFromACrashedLayout2SeedIsGone(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := os.WriteFile(filepath.Join(r.ws, "layout"), []byte("2\n"), 0o600); err != nil { // what a crashed layout 2 seed left
		t.Fatal(err)
	}
	if err := r.s.Seed(context.Background(), r.req()); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if l, err := Layout(r.ws); err != nil || l != 1 {
		t.Errorf("layout %d %v, want 1", l, err)
	}
	if _, err := os.Stat(filepath.Join(r.work, ".git")); err != nil {
		t.Errorf("layout 1 has no repository in work/: %v", err)
	}
}

func TestAnAgentIsAnIndependentCloneWithItsOwnBranchAndNothingOfTheStageIsLeft(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil {
		t.Fatal(err)
	}
	if err := r.s.AddAgent(context.Background(), r.agentReq("a2")); err != nil {
		t.Fatalf("add agent: %v", err)
	}
	a2, main := filepath.Join(r.work, "a2"), filepath.Join(r.work, "main")
	if got := gitOut(t, a2, "symbolic-ref", "HEAD"); got != "refs/heads/cirak/a2" {
		t.Errorf("HEAD is %q", got)
	}
	for _, p := range []string{"objects/info/alternates", "commondir", "shallow", "logs"} {
		if _, err := os.Lstat(filepath.Join(a2, ".git", p)); err == nil {
			t.Errorf("the copy shares or keeps %s", p)
		}
	}
	// the copy is the container user's to write: GrantTree set an access list on it (a directory moved in by rename keeps its own, so without the grant the agent could not write)
	for _, p := range []string{a2, filepath.Join(a2, "README.md")} {
		if _, err := unix.Getxattr(p, "system.posix_acl_access", make([]byte, 512)); err != nil {
			t.Errorf("%s has no access list: %v", p, err)
		}
	}
	if fi, err := os.Lstat(filepath.Join(a2, ".git")); err != nil || !fi.IsDir() {
		t.Errorf(".git is not a directory: %v", err)
	}
	if got := gitOut(t, a2, "remote", "get-url", "origin"); got != testRemote.URL() {
		t.Errorf("origin %q", got)
	}
	// neither sees the other's change
	if err := os.WriteFile(filepath.Join(a2, "only-in-a2.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(main, "only-in-a2.txt")); err == nil {
		t.Error("main sees a2's file")
	}
	if es, err := os.ReadDir(filepath.Join(r.ws, "stage")); err == nil && len(es) != 0 {
		t.Errorf("the stage holds %v", names(t, filepath.Join(r.ws, "stage")))
	}
	if ag, _ := Agents(r.ws); strings.Join(ag, ",") != "a2,main" {
		t.Errorf("agents %v", ag)
	}
}

func TestAnAgentNameThatIsTakenIsRefusedAndTheExistingOneIsUntouched(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(r.work, "main", "mine.txt")
	if err := os.WriteFile(mark, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := r.s.AddAgent(context.Background(), r.agentReq("main"))
	var se *Error
	if !errors.As(err, &se) || se.Reason != ReasonAgentExists {
		t.Fatalf("err %v, want %s", err, ReasonAgentExists)
	}
	if b, err := os.ReadFile(mark); err != nil || string(b) != "mine" {
		t.Errorf("the existing agent was touched: %v", err)
	}
	// a directory the container made meanwhile is a taken name too, and nothing in work/ changes
	if err := os.Mkdir(filepath.Join(r.work, "a3"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.s.AddAgent(context.Background(), r.agentReq("a3")); !errors.As(err, &se) || se.Reason != ReasonAgentExists {
		t.Fatalf("err %v, want %s for a taken directory", err, ReasonAgentExists)
	}
	if es := names(t, filepath.Join(r.work, "a3")); len(es) != 0 {
		t.Errorf("the taken directory was written into: %v", es)
	}
}

func TestAnAgentNeedsFreeSpaceBeforeAnythingIsCloned(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil {
		t.Fatal(err)
	}
	q := r.agentReq("a2")
	q.Space = func() error { return errors.New("full") }
	err := r.s.AddAgent(context.Background(), q)
	var se *Error
	if !errors.As(err, &se) || se.Reason != ReasonNoSpace {
		t.Fatalf("err %v, want %s", err, ReasonNoSpace)
	}
	if _, err := os.Stat(filepath.Join(r.ws, "stage")); err == nil {
		if es := names(t, filepath.Join(r.ws, "stage")); len(es) != 0 {
			t.Errorf("a clone was started before the space check: %v", es)
		}
	}
	q.Space = nil // a request without the check is not clean
	if err := r.s.AddAgent(context.Background(), q); !errors.As(err, &se) || se.Reason != ReasonInvalid {
		t.Errorf("err %v, want %s for no space check", err, ReasonInvalid)
	}
}

func TestARepositoryWhoseOwnBranchIsNamedCirakBlocksTheAgentBranchAndNothingIsMovedIn(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	gitIn(t, r.source, "branch", "-m", "main", "cirak") // the default branch is now `cirak`: a ref cannot be a branch and a directory of branches
	r.s.Floor = func(int, int, int) bool { return true }
	err := r.s.Seed(context.Background(), r.layout2())
	var se *Error
	if !errors.As(err, &se) || se.Reason != ReasonAgentBranch {
		t.Fatalf("err %v, want %s", err, ReasonAgentBranch)
	}
}

func TestAnAgentNameThatIsNotCleanIsRefused(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil { // a finished layout 2 workspace: only the name check can refuse the names below
		t.Fatal(err)
	}
	for _, bad := range []string{"", "Main", "1a", "a b", "../x", "a/b", ".git", strings.Repeat("a", 17), "a\x00"} {
		var se *Error
		if err := r.s.AddAgent(context.Background(), r.agentReq(bad)); !errors.As(err, &se) || se.Reason != ReasonInvalid {
			t.Errorf("%q: err %v, want %s", bad, err, ReasonInvalid)
		}
		if es := names(t, r.work); len(es) != 1 || es[0] != "main" {
			t.Errorf("%q: work/ holds %v after a refused name", bad, es)
		}
		q := r.layout2()
		q.Agent = bad
		if bad != "" {
			if err := r.s.Seed(context.Background(), q); !errors.As(err, &se) || se.Reason != ReasonInvalid {
				t.Errorf("seed %q: err %v, want %s", bad, err, ReasonInvalid)
			}
		}
	}
}

// recGit wraps real git: it records every argv and lets a test act after a step (a git that writes a reflog anyway).
type recGit struct {
	Git
	argvs [][]string
	after func(spec projects.RunSpec)
}

func (g *recGit) Run(ctx context.Context, spec projects.RunSpec) (projects.RunResult, error) {
	g.argvs = append(g.argvs, spec.Argv)
	res, err := g.Git.Run(ctx, spec)
	if g.after != nil && err == nil && res.ExitCode == 0 {
		g.after(spec)
	}
	return res, err
}

func has(argv []string, w string) bool {
	for _, a := range argv {
		if a == w {
			return true
		}
	}
	return false
}

// The branch is made by `git branch` and `git symbolic-ref`, never by a command that checks a tree out (no filter, no hook can run, A2 2.2 P3-1); the reflog git may write for it is
// removed from the copy before it is moved in.
func TestTheAgentBranchIsMadeWithoutACheckoutAndAReflogGitWroteIsRemoved(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil {
		t.Fatal(err)
	}
	g := &recGit{Git: r.s.Git}
	g.after = func(spec projects.RunSpec) {
		if has(spec.Argv, "branch") { // a git that logs the new ref although it was told not to
			for _, a := range spec.Argv {
				if gd, ok := strings.CutPrefix(a, "--git-dir="); ok {
					_ = os.MkdirAll(filepath.Join(gd, "logs", "refs"), 0o755)
					_ = os.WriteFile(filepath.Join(gd, "logs", "HEAD"), []byte("host identity and path\n"), 0o644)
				}
			}
		}
	}
	r.s.Git = g
	if err := r.s.AddAgent(context.Background(), r.agentReq("a2")); err != nil {
		t.Fatal(err)
	}
	var sawBranch, sawSym bool
	for _, a := range g.argvs {
		if has(a, "switch") || has(a, "checkout") {
			t.Errorf("the branch step checks a tree out: %v", a)
		}
		sawBranch = sawBranch || has(a, "branch") && has(a, "cirak/a2")
		sawSym = sawSym || has(a, "symbolic-ref") && has(a, "refs/heads/cirak/a2")
	}
	if !sawBranch || !sawSym {
		t.Errorf("the branch step is not git branch and git symbolic-ref: %v", g.argvs)
	}
	if _, err := os.Lstat(filepath.Join(r.work, "a2", ".git", "logs")); err == nil {
		t.Error("the reflog git wrote is in the copy that was moved in")
	}
}

// The rename never replaces: a name the container makes between the check and the rename is a taken name, the directory it made is untouched, and the stage copy is removed.
func TestANameTheContainerMakesJustBeforeTheRenameIsNotReplaced(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil {
		t.Fatal(err)
	}
	agentBeforeRename = func() { _ = os.Mkdir(filepath.Join(r.work, "a4"), 0o755) } // an empty directory: a plain rename would replace it
	t.Cleanup(func() { agentBeforeRename = func() {} })
	err := r.s.AddAgent(context.Background(), r.agentReq("a4"))
	var se *Error
	if !errors.As(err, &se) || se.Reason != ReasonAgentExists {
		t.Fatalf("err %v, want %s", err, ReasonAgentExists)
	}
	if es := names(t, filepath.Join(r.work, "a4")); len(es) != 0 {
		t.Errorf("the directory of the container was replaced: %v", es)
	}
	if es, err := os.ReadDir(filepath.Join(r.ws, "stage")); err == nil && len(es) != 0 {
		t.Errorf("the stage copy was left: %d entries", len(es))
	}
}

// P3-1 of #2027: WorkNames lists every name in work/, whatever it is (a plain directory, a file, a link, a directory that holds no repository), and only those names; Agents lists the real ones.
func TestWorkNamesListsEveryNameInWorkAndAgentsOnlyTheRepositories(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil {
		t.Fatal(err)
	}
	_ = os.Mkdir(filepath.Join(r.work, "a2"), 0o755)
	_ = os.WriteFile(filepath.Join(r.work, "a3"), []byte("x"), 0o644)
	_ = os.Symlink("/etc", filepath.Join(r.work, "a4"))
	got, err := WorkNames(r.ws)
	if err != nil || strings.Join(got, ",") != "a2,a3,a4,main" {
		t.Errorf("WorkNames %v %v", got, err)
	}
	if ag, _ := Agents(r.ws); strings.Join(ag, ",") != "main" {
		t.Errorf("Agents %v", ag)
	}
	if _, err := WorkNames("relative/dir"); err == nil {
		t.Error("a relative directory was accepted")
	}
}

// P3-1 of #2026 (task #2044): a directory is an agent only when its `.git` is a real directory; a file or a link under that name (the container can make either) is not.
func TestADirectoryWhoseGitIsAFileOrALinkIsNotAnAgent(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil {
		t.Fatal(err)
	}
	for name, mk := range map[string]func(dir string){
		"a2": func(d string) { _ = os.WriteFile(filepath.Join(d, ".git"), []byte("gitdir: /etc\n"), 0o644) },
		"a3": func(d string) { _ = os.Symlink(filepath.Join(r.work, "main", ".git"), filepath.Join(d, ".git")) },
		"a4": func(d string) {},
	} {
		d := filepath.Join(r.work, name)
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		mk(d)
	}
	_ = os.Symlink(filepath.Join(r.work, "main"), filepath.Join(r.work, "a5")) // a link to a real agent under another name
	if ag, err := Agents(r.ws); err != nil || strings.Join(ag, ",") != "main" {
		t.Errorf("Agents %v %v, want only main", ag, err)
	}
}

// task #2079, review #2076 P2-2: a work/ the container filled with more entries than the readers take is an error, not a long scan.
func TestAWorkDirectoryWithTooManyEntriesIsAnErrorForTheReaders(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.layout2()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxWorkEntries+10; i++ {
		f, err := os.Create(filepath.Join(r.work, "x"+strconv.Itoa(i)))
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	if _, err := Agents(r.ws); err == nil {
		t.Error("Agents listed a work/ with more entries than the bound")
	}
	if _, err := WorkNames(r.ws); err == nil {
		t.Error("WorkNames listed a work/ with more entries than the bound")
	}
}
