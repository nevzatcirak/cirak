package publish

import (
	"context"
	"errors"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// BRANCH-CATCH-UP (D220): a person commits on the branch the Bridge published; CatchUp takes it in. Real git over local repositories, a fake provider standing for the helper container.

type fakeCatchUp struct {
	t       *testing.T
	repo    string // the agent's repository: what the helper would add the bundle to
	out     docker.CatchUpOutcome
	err     error
	asks    []string
	verifed bool
}

func (f *fakeCatchUp) CatchUp(_ context.Context, id workspace.ID, agent, branch, last, tip, bundle string) (docker.CatchUpOutcome, error) {
	f.asks = append(f.asks, strings.Join([]string{string(id), agent, branch, last, tip}, " "))
	if f.err != nil {
		return 0, f.err
	}
	// the bundle is what the helper is told: it verifies against the agent's repository and holds exactly tip
	c := exec.Command("git", "-C", f.repo, "bundle", "verify", bundle)
	if b, err := c.CombinedOutput(); err != nil {
		f.t.Errorf("the bundle does not verify against the agent's repository: %v %s", err, b)
	} else {
		f.verifed = true
	}
	return f.out, nil
}

// persons simulates a person at GitHub: commits on the branch, as another author.
func persons(t *testing.T, r *rig, branch string, authors []string, files ...string) string {
	t.Helper()
	w := filepath.Join(t.TempDir(), "w")
	git(t, filepath.Dir(w), "clone", "-q", r.remote, w)
	git(t, w, "switch", "-q", branch)
	for i, f := range files {
		p := filepath.Join(w, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("person\n"), 0o644)
		git(t, w, "add", "-A")
		a := authors[i%len(authors)]
		c := exec.Command("git", "commit", "-q", "-m", "by a person")
		c.Dir = w
		c.Env = []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=p", "GIT_AUTHOR_EMAIL=" + a, "GIT_COMMITTER_NAME=p", "GIT_COMMITTER_EMAIL=committer@example.com"}
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, b)
		}
	}
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/"+branch)
	return git(t, w, "rev-parse", "HEAD")
}

type cuRig struct {
	*rig
	cu    *fakeCatchUp
	first string // the commit the Bridge published
}

func newCURig(t *testing.T) *cuRig {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	first := git(t, r.agent, "rev-parse", "HEAD")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	cu := &fakeCatchUp{t: t, repo: r.agent, out: docker.CatchUpMoved}
	r.pub.UseCatchUp(cu)
	return &cuRig{rig: r, cu: cu, first: first}
}

func (c *cuRig) recorded() entry {
	rec, err := loadRecord(c.reg, "proj")
	if err != nil {
		c.t.Fatal(err)
	}
	_, e, _ := rec.entryFor(string(c.req().WorkspaceID), "main", "a1")
	return e
}

func TestCatchUpTakesInWhatAPersonCommittedAndTheRecordFollows(t *testing.T) {
	c := newCURig(t)
	tip := persons(t, c.rig, "feat/cirak-main", []string{"alice@example.com", "bob@example.com"}, "p1.txt", "p2.txt", "p3.txt")
	res, err := c.pub.CatchUp(context.Background(), c.req())
	if err != nil {
		t.Fatal(err)
	}
	if res.State != CatchUpMoved || res.Tip != tip || res.Commits != 3 || res.Authors != 2 || res.Branch != "feat/cirak-main" {
		t.Errorf("%+v", res)
	}
	if len(c.cu.asks) != 1 || !strings.HasSuffix(c.cu.asks[0], c.first+" "+tip) || !c.cu.verifed {
		t.Errorf("the provider was asked %v (verified %v)", c.cu.asks, c.cu.verifed)
	}
	if e := c.recorded(); e.Commit != tip || e.Pending != "" || e.Waiting != 0 || e.Authors != 2 {
		t.Errorf("record %+v", e)
	}
	if got := git(t, c.clone, "rev-parse", "refs/cirak/published/main/a1"); got != tip {
		t.Errorf("published ref %q", got)
	}
	if out := exec.Command("git", "--git-dir="+filepath.Join(c.clone, ".git"), "rev-parse", "-q", "--verify", "refs/cirak/catchup/main/a1"); out.Run() == nil {
		t.Error("the catch-up ref was left")
	}
	log := c.logs.String()
	if !strings.Contains(log, "workspace_catch_up") || !strings.Contains(log, "authors=2") || strings.Contains(log, "alice") || strings.Contains(log, "example.com") {
		t.Errorf("audit: %s", log)
	}
	// the agent's copy follows (what the helper did), and the next publication is a normal one
	git(t, c.agent, "fetch", "-q", "--no-tags", filepath.Join(c.remote), "refs/heads/feat/cirak-main:refs/remotes/github/feat/cirak-main")
	git(t, c.agent, "merge", "-q", "--ff-only", "refs/remotes/github/feat/cirak-main")
	commit(t, c.agent, "mine.txt", "m\n")
	tip2 := git(t, c.agent, "rev-parse", "HEAD")
	c.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		p := filepath.Join(dir, "branch.bundle")
		git(t, c.agent, "bundle", "create", p, "refs/heads/cirak/a1", "^"+tip)
		return p, docker.BundleMade
	}
	if res, err := c.pub.Publish(context.Background(), c.req()); err != nil || res.Tip != tip2 || res.Base != tip {
		t.Fatalf("publish after the catch-up: %+v %v", res, err)
	}
}

func TestCatchUpThatWaitsRecordsHowManyAndAPublishWithoutTheMergeIsRefused(t *testing.T) {
	c := newCURig(t)
	c.cu.out = docker.CatchUpOwn
	tip := persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, "p1.txt", "p2.txt")
	res, err := c.pub.CatchUp(context.Background(), c.req())
	if err != nil || res.State != CatchUpWaits || res.Commits != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if e := c.recorded(); e.Commit != tip || e.Waiting != 2 {
		t.Errorf("record %+v", e)
	}
	// the agent has commits of its own and has not merged: the publication does not descend from the new base
	git(t, c.agent, "fetch", "-q", "--no-tags", c.remote, "refs/heads/feat/cirak-main:refs/remotes/github/feat/cirak-main")
	commit(t, c.agent, "mine.txt", "m\n")
	c.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		p := filepath.Join(dir, "branch.bundle")
		git(t, c.agent, "bundle", "create", p, "refs/heads/cirak/a1", "^"+c.first)
		return p, docker.BundleMade
	}
	if _, err := c.pub.Publish(context.Background(), c.req()); err == nil || err.Word != WordNotDescendant {
		t.Errorf("a publish without the merge: %v", err)
	}
	// after the merge it is a normal publication and the waiting count is cleared
	git(t, c.agent, "merge", "-q", "--no-edit", "refs/remotes/github/feat/cirak-main")
	tip2 := git(t, c.agent, "rev-parse", "HEAD")
	c.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		p := filepath.Join(dir, "branch.bundle")
		git(t, c.agent, "bundle", "create", p, "refs/heads/cirak/a1", "^"+tip)
		return p, docker.BundleMade
	}
	if res, err := c.pub.Publish(context.Background(), c.req()); err != nil || res.Tip != tip2 {
		t.Fatalf("%+v %v", res, err)
	}
	if e := c.recorded(); e.Waiting != 0 || e.Commit != tip2 {
		t.Errorf("record %+v", e)
	}
}

func TestCatchUpWithNothingNewTouchesNothing(t *testing.T) {
	c := newCURig(t)
	seen := len(c.g.specs)
	res, err := c.pub.CatchUp(context.Background(), c.req())
	if err != nil || res.State != CatchUpUpToDate || len(c.cu.asks) != 0 {
		t.Errorf("%+v %v %v", res, err, c.cu.asks)
	}
	for _, sp := range c.g.specs[seen:] { // the call asked GitHub for the one ref and fetched nothing
		if strings.Contains(strings.Join(sp.Argv, " "), " fetch ") {
			t.Errorf("a fetch when nothing was new: %v", sp.Argv)
		}
	}
}

func TestCatchUpRefusesWhatItMustNotTakeIn(t *testing.T) {
	cases := []struct {
		name  string
		setup func(c *cuRig)
		want  string
	}{
		{"a rewritten branch", func(c *cuRig) {
			w := filepath.Join(t.TempDir(), "w")
			git(t, filepath.Dir(w), "clone", "-q", c.remote, w)
			git(t, w, "switch", "-q", "feat/cirak-main")
			git(t, w, "reset", "-q", "--hard", "HEAD~1")
			commit(t, w, "other.txt", "o\n")
			git(t, w, "push", "-q", "-f", "origin", "HEAD:refs/heads/feat/cirak-main")
		}, WordCatchUpDiverged},
		{"a workflow file", func(c *cuRig) { persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, ".github/workflows/ci.yml") }, WordWorkflowChange},
		{"a CODEOWNERS file", func(c *cuRig) { persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, ".github/CODEOWNERS") }, WordCodeowners},
		{"too many commits", func(c *cuRig) {
			c.cfg.MaxCommits = 2
			persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, "1", "2", "3")
		}, WordTooBig},
		{"too many paths", func(c *cuRig) {
			c.cfg.MaxPaths = 1
			persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, "1", "2")
		}, WordTooBig},
		{"a branch that is gone", func(c *cuRig) { git(t, c.remote, "update-ref", "-d", "refs/heads/feat/cirak-main") }, WordCatchUpGone},
	}
	for _, tc := range cases {
		c := newCURig(t)
		tc.setup(c)
		before := c.recorded()
		_, err := c.pub.CatchUp(context.Background(), c.req())
		if err == nil || err.Word != tc.want {
			t.Errorf("%s: %v, want %s", tc.name, err, tc.want)
		}
		if len(c.cu.asks) != 0 {
			t.Errorf("%s: the provider was asked", tc.name)
		}
		if after := c.recorded(); after != before {
			t.Errorf("%s: the record changed: %+v", tc.name, after)
		}
	}
}

func TestCatchUpAnswersARunningWorkspaceAndUnpublishedAgentsWithTheirOwnWords(t *testing.T) {
	c := newCURig(t)
	persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, "p1.txt")
	before := c.recorded()
	for _, reason := range []string{workspace.ReasonBusy, workspace.ReasonNotStopped, workspace.ReasonAgentRunning} {
		c.cu.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: reason}
		if _, err := c.pub.CatchUp(context.Background(), c.req()); err == nil || err.Word != WordWorkspaceRunning {
			t.Errorf("%s: %v", reason, err)
		}
	}
	c.cu.err = errors.New("boom")
	if _, err := c.pub.CatchUp(context.Background(), c.req()); err == nil || err.Word != WordUnreachable {
		t.Errorf("%v", err)
	}
	if c.recorded() != before {
		t.Error("the record changed after a refusal")
	}
	req := c.req()
	req.Agent = "a2"
	if _, err := c.pub.CatchUp(context.Background(), req); err == nil || err.Word != WordNotPublished {
		t.Errorf("an agent nothing was published for: %v", err)
	}
	c.pub.UseCatchUp(nil)
	if _, err := c.pub.CatchUp(context.Background(), c.req()); err == nil || err.Word != WordOff {
		t.Errorf("no provider: %v", err)
	}
}

func TestCatchUpGitsNeverForceDeleteOrReachBeyondTheOneBranch(t *testing.T) {
	c := newCURig(t)
	persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, "p1.txt")
	c.g.specs = nil
	if _, err := c.pub.CatchUp(context.Background(), c.req()); err != nil {
		t.Fatal(err)
	}
	fetches := 0
	for _, s := range c.g.specs {
		line := strings.Join(s.Argv, " ")
		if strings.Contains(line, " push ") || strings.Contains(line, "--force") || strings.Contains(line, "--tags") || strings.Contains(line, "--mirror") || strings.Contains(line, "--all") {
			t.Errorf("a git of a catch-up: %v", s.Argv)
		}
		for _, a := range s.Argv {
			if a == "fetch" {
				fetches++
				if !strings.Contains(line, "--no-tags") || !strings.Contains(line, "--no-recurse-submodules") || !strings.Contains(line, "+refs/heads/feat/cirak-main:refs/cirak/catchup/main/a1") {
					t.Errorf("the fetch is not the closed one: %v", s.Argv)
				}
			}
		}
		if strings.Contains(strings.Join(s.Env, " ")+line, token) {
			t.Errorf("a token in %v", s.Argv)
		}
	}
	if fetches != 1 {
		t.Errorf("%d fetches", fetches)
	}
}

func TestCatchUpWithADirtyTreeIsAWaitToo(t *testing.T) {
	c := newCURig(t)
	c.cu.out = docker.CatchUpDirty
	persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, "p1.txt")
	res, err := c.pub.CatchUp(context.Background(), c.req())
	if err != nil || res.State != CatchUpWaits || c.recorded().Waiting != 1 {
		t.Errorf("%+v %v %+v", res, err, c.recorded())
	}
}

func TestCatchUpRefusesWhileAnEarlierPublicationOfTheBranchDidNotFinish(t *testing.T) {
	c := newCURig(t)
	persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, "p1.txt")
	if err := saveRecord(c.reg, "proj", c.req().WorkspaceID, "main", "a1", func(e *entry) { e.Pending = strings.Repeat("c", 40) }, c.pub.now()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.pub.CatchUp(context.Background(), c.req()); err == nil || err.Word != WordCatchUpPending || len(c.cu.asks) != 0 {
		t.Errorf("%v %v", err, c.cu.asks)
	}
}

// FIX-2853 P2-2 (#2861): the rule that widens `accept` (a prerequisite that is an ancestor of the last published commit is the Bridge's own) has a negative side: a bundle that names as a
// boundary a commit of the Bridge's per-project clone that is NOT in the history of the last published commit (another agent's published ref, here a side branch) is still refused.
func TestABoundaryThatIsNotInTheHistoryOfTheLastPublishedCommitIsStillRefused(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	last := git(t, r.agent, "rev-parse", "HEAD")
	// another commit of the clone: not an ancestor of its default branch, not an ancestor of <last>
	git(t, r.clone, "switch", "-q", "-c", "side")
	commit(t, r.clone, "side.txt", "side\n")
	side := git(t, r.clone, "rev-parse", "HEAD")
	git(t, r.clone, "switch", "-q", "main")
	git(t, r.agent, "fetch", "-q", r.clone, "side")
	git(t, r.agent, "merge", "-q", "--no-edit", "--allow-unrelated-histories", side)
	r.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		p := filepath.Join(dir, "branch.bundle")
		git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "^"+last, "^"+side)
		return p, docker.BundleMade
	}
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordNotDescendant {
		t.Fatalf("a boundary outside the history of the last commit: %q", word(err))
	}
}

// FIX-2853 P2-3 and P3-1 (#2861): what a person pushed is measured after the fetch: a blob over the per-object bound refuses the catch-up (the helper is never asked), and neither the catch-up ref
// nor the objects of the refused fetch stay in the Bridge's clone.
func TestACatchUpOfABlobOverTheObjectBoundIsRefusedAndLeavesNothingInTheClone(t *testing.T) {
	c := newCURig(t)
	w := filepath.Join(t.TempDir(), "w")
	git(t, filepath.Dir(w), "clone", "-q", c.remote, w)
	git(t, w, "switch", "-q", "feat/cirak-main")
	commit(t, w, "big.bin", strings.Repeat("y", 8192))
	git(t, w, "push", "-q", "origin", "feat/cirak-main")
	tip := git(t, w, "rev-parse", "HEAD")
	cfg := c.cfg
	cfg.MaxObjectBytes = 1024
	c.pub.cfg = func() Config { return cfg }
	if _, err := c.pub.CatchUp(context.Background(), c.req()); err == nil || err.Word != WordTooBig {
		t.Fatalf("a blob over the bound: %v", err)
	}
	if len(c.cu.asks) != 0 {
		t.Errorf("the helper was asked: %v", c.cu.asks)
	}
	if exec.Command("git", "--git-dir="+filepath.Join(c.clone, ".git"), "rev-parse", "-q", "--verify", "refs/cirak/catchup/main/a1").Run() == nil {
		t.Error("the catch-up ref was left after a refusal")
	}
	if exec.Command("git", "--git-dir="+filepath.Join(c.clone, ".git"), "cat-file", "-e", tip).Run() == nil {
		t.Error("the objects of the refused fetch are still in the clone")
	}
	if e := c.recorded(); e.Commit != c.first {
		t.Errorf("the record moved: %+v", e)
	}
	// within the bound the same commits are taken in
	cfg.MaxObjectBytes = 1 << 20
	if res, err := c.pub.CatchUp(context.Background(), c.req()); err != nil || res.State != CatchUpMoved {
		t.Fatalf("within the bound: %+v %v", res, err)
	}
}

// FIX-2853 P3-2: two catch-ups (or a catch-up and a publication) of one project at once: the second is told the project is busy.
func TestACatchUpWhileTheProjectIsBusyIsToldSo(t *testing.T) {
	c := newCURig(t)
	persons(t, c.rig, "feat/cirak-main", []string{"a@x"}, "p1.txt")
	lk := c.pub.lockFor("proj")
	lk.Lock()
	_, err := c.pub.CatchUp(context.Background(), c.req())
	lk.Unlock()
	if err == nil || err.Word != WordBusy {
		t.Fatalf("%v", err)
	}
	if len(c.cu.asks) != 0 {
		t.Errorf("the helper was asked while busy")
	}
}

// FIX-2853 P3-5 (D's #2943): the bound is exact. A blob of exactly MaxObjectBytes is kept; one byte over is refused (the mutant "bound +4096" read both as kept).
func TestACatchUpBlobOfExactlyTheObjectBoundIsTakenInAndOneByteOverIsRefused(t *testing.T) {
	for _, c := range []struct {
		size int
		over bool
	}{{1024, false}, {1025, true}} {
		cu := newCURig(t)
		w := filepath.Join(t.TempDir(), "w")
		git(t, filepath.Dir(w), "clone", "-q", cu.remote, w)
		git(t, w, "switch", "-q", "feat/cirak-main")
		commit(t, w, "blob.bin", strings.Repeat("z", c.size))
		git(t, w, "push", "-q", "origin", "feat/cirak-main")
		cfg := cu.cfg
		cfg.MaxObjectBytes = 1024
		cu.pub.cfg = func() Config { return cfg }
		res, err := cu.pub.CatchUp(context.Background(), cu.req())
		if c.over {
			if err == nil || err.Word != WordTooBig {
				t.Errorf("%d bytes: %+v %v", c.size, res, err)
			}
		} else if err != nil || res.State != CatchUpMoved {
			t.Errorf("%d bytes: %+v %v", c.size, res, err)
		}
	}
}

// FIX-2853 P3-6 (D's #2943): the clone is measured again AFTER the fetch: a clone that was within half of its cap before and passes the whole cap with what the fetch brought is refused (the mutant
// "clone-size check removed" took the bytes in).
func TestACatchUpThatFillsTheCloneOverItsCapAfterTheFetchIsRefused(t *testing.T) {
	c := newCURig(t)
	d0 := diskUse(filepath.Join(c.clone, ".git"))
	const brought = 100 << 10
	limit := d0 + brought/2 // within half of it before (d0 is a few KiB), over it by what the fetch brings, and not over twice of it
	w := filepath.Join(t.TempDir(), "w")
	git(t, filepath.Dir(w), "clone", "-q", c.remote, w)
	git(t, w, "switch", "-q", "feat/cirak-main")
	noise := make([]byte, brought) // does not compress
	rand.New(rand.NewSource(7)).Read(noise)
	if err := os.WriteFile(filepath.Join(w, "noise.bin"), noise, 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, w, "add", "noise.bin")
	git(t, w, "commit", "-q", "-m", "noise")
	git(t, w, "push", "-q", "origin", "feat/cirak-main")
	if d0 > limit/2 {
		t.Fatalf("the clone before the fetch (%d) is not within half of the cap (%d)", d0, limit)
	}
	cfg := c.cfg
	cfg.CloneMaxBytes, cfg.MaxObjectBytes = limit, 1<<30
	c.pub.cfg = func() Config { return cfg }
	if _, err := c.pub.CatchUp(context.Background(), c.req()); err == nil || err.Word != WordCloneFull {
		t.Fatalf("a clone over its cap after the fetch: %v", err)
	}
	if len(c.cu.asks) != 0 {
		t.Errorf("the helper was asked")
	}
	if e := c.recorded(); e.Commit != c.first {
		t.Errorf("the record moved: %+v", e)
	}
}
