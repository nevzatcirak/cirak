package publish

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// FIX-2143-2 (task #2165): the four P2 and the small P3 of review #2161.

func (r *rig) bundleAfter(base string) {
	r.madeBy(func(t *testing.T, r *rig, p string) { // what `cirak-ws-run bundle` makes with a base: the branch since it
		git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "^"+base)
	})
}

func (r *rig) forgetPublishedObjects() { // as if the fetch back after the publication had failed
	git(r.t, r.clone, "update-ref", "-d", "refs/cirak/published/main/a1")
	git(r.t, r.clone, "reflog", "expire", "--expire=now", "--all")
	git(r.t, r.clone, "gc", "-q", "--prune=now")
}

// P2-2 (a): the push landed and the fetch back failed once; the record says tip, the clone lacks it. The next publication fetches it before it checks, and is not refused for ever.
func TestAFailedFetchBackIsHealedByTheNextPublication(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	t1 := git(t, r.agent, "rev-parse", "HEAD")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	r.forgetPublishedObjects()
	if r.cloneHas(t1) {
		t.Fatal("the test did not remove the published commit")
	}
	commit(t, r.agent, "f2.txt", "2\n")
	r.bundleAfter(t1)
	res, err := r.pub.Publish(context.Background(), r.req())
	if err != nil {
		t.Fatalf("the second publication is refused: %v", err)
	}
	if res.Base != t1 {
		t.Errorf("base %s want %s", res.Base, t1)
	}
}

// ... and when GitHub does not have the commit either, the answer is the word of a lost base, not "not a descendant".
func TestAPublishedCommitThatNobodyHasAnyMoreIsABaseLost(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	t1 := git(t, r.agent, "rev-parse", "HEAD")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	r.forgetPublishedObjects()
	// GitHub lost the branch's objects too, but the ref still names the same commit: the record and the remote agree and the object is nowhere
	git(t, r.remote, "update-ref", "-d", "refs/heads/feat/cirak-main")
	git(t, r.remote, "reflog", "expire", "--expire=now", "--all")
	git(t, r.remote, "prune", "--expire=now")
	if err := saveRecord(r.reg, "proj", r.req().WorkspaceID, "main", "a1", func(e *entry) { e.Commit = t1 }, time.Now()); err != nil {
		t.Fatal(err)
	}
	// the remote branch is gone: the stale record is dropped, and the publication starts over from the beginning
	commit(t, r.agent, "f2.txt", "2\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatalf("a record whose branch was deleted on GitHub must not stick: %v", err)
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got == "" {
		t.Error("nothing was pushed")
	}
}

// P2-2 (b): the agent rewrote the published commit. The refusal names the way out, and the way out works: the person deletes the branch the Bridge made, and publishes again.
func TestARewrittenBranchHasAWayOutInWords(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	t1 := git(t, r.agent, "rev-parse", "HEAD")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	git(t, r.agent, "reset", "-q", "--hard", "HEAD~1")
	commit(t, r.agent, "f1.txt", "rewritten\n")
	r.bundleAfter(t1)
	_, err := r.pub.Publish(context.Background(), r.req())
	if word(err) != WordNotDescendant {
		t.Fatalf("%q", word(err))
	}
	if !strings.Contains(err.Sentence(), "delete the branch the Bridge made for it on GitHub") {
		t.Errorf("the sentence names no way out: %q", err.Sentence())
	}
	git(t, r.remote, "update-ref", "-d", "refs/heads/feat/cirak-main")
	r.madeBy(func(t *testing.T, r *rig, p string) {
		git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "--not", "--remotes=origin")
	})
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatalf("after the person deleted the branch: %v", err)
	}
}

// P2-2 (c): a workspace made again: the helper says the repository does not have the base; that is a word of its own, with the way out in its sentence.
func TestAHelperThatHasNotTheBaseIsABaseLost(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	r.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) { return "", docker.BundleBadBase }
	_, err := r.pub.Publish(context.Background(), r.req())
	if word(err) != WordBaseLost || !strings.Contains(err.Sentence(), "delete the branch") {
		t.Fatalf("%q %q", word(err), err.Sentence())
	}
}

// the provider's "workspace busy" is a word of its own, not "GitHub could not be reached" (review #2161 P3-3) and not "this project is being published, try again" (FIX-W25 place 3: trying again does not help, the workspace is to be stopped)
func TestARunningWorkspaceIsBusyNotUnreachable(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	r.pub.b = busyBundler{}
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordWorkspaceRunning {
		t.Fatalf("%q", word(err))
	}
}

// a damaged record has a word of its own (P3-8)
func TestADamagedRecordHasAWordOfItsOwn(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if err := os.MkdirAll(filepath.Join(r.reg, "proj"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.reg, "proj", recordFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordRecordDamaged {
		t.Fatalf("%q", word(err))
	}
}

// P2-3: the published branches live in the clone; its share is bounded, a replaced tip's objects are pruned.
func TestTheCloneCannotFillWithPublishedBranches(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", strings.Repeat("0123456789abcdef", 1024))
	c := r.cfg
	c.CloneMaxBytes = 2 // the clone is past half of this
	r.pub.cfg = func() Config { return c }
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordCloneFull {
		t.Fatalf("%q", word(err))
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != "" {
		t.Errorf("pushed: %q", got)
	}
	c.CloneMaxBytes = 1 << 30
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	var gc bool
	for _, s := range r.g.specs {
		if j := strings.Join(s.Argv, " "); strings.Contains(j, "--git-dir="+filepath.Join(r.clone, ".git")+" gc --quiet --prune=") {
			gc = true
		}
	}
	if !gc {
		t.Error("the clone was not pruned after the fetch back")
	}
}

// P2-4: git starts one thread per CPU in index-pack and every thread has a stack in the address space the limit bounds; every git of a publication is told to use one.
func TestEveryGitOfAPublicationUsesOneThread(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	if len(r.g.specs) == 0 {
		t.Fatal("no git ran")
	}
	for _, s := range r.g.specs {
		j := strings.Join(s.Argv, " ")
		if !strings.Contains(j, "-c pack.threads=1") || !strings.Contains(j, "-c index.threads=1") {
			t.Errorf("a git without the thread limits: %v", s.Argv)
		}
	}
}

// the limits' values are pinned by literals, not by the constants themselves (review #2161 P3-1: a mutant that raised the memory limit survived)
func TestTheGitLimitsAreTheValuesTheDocumentationNames(t *testing.T) {
	if GitMemoryKiB != 524288 || GitCPUSeconds != 120 || GitFileBlocks != 524288 {
		t.Errorf("%d %d %d", GitMemoryKiB, GitCPUSeconds, GitFileBlocks)
	}
	g := &ExecGit{Path: "/bin/sh"}
	res, err := g.Run(context.Background(), GitSpec{Argv: []string{"git", "-c", `printf "%s %s %s" "$(ulimit -v)" "$(ulimit -t)" "$(ulimit -f)"`}, Env: []string{"PATH=/usr/bin:/bin"}, Dir: t.TempDir()})
	if err != nil || string(res.Stdout) != "524288 120 524288" {
		t.Errorf("%v %q", err, res.Stdout)
	}
}

// P3-1: a COMMIT that inflates over the bound is refused as a blob is (a bundle of a few hundred bytes, 32 MiB of commit).
func TestACommitThatInflatesOverTheBoundIsRefused(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	r.madeBy(func(t *testing.T, r *rig, p string) { bombObject(t, r, p, 15, true) }) // 1 KiB x 2^15 = 32 MiB
	_, err := r.pub.Publish(context.Background(), r.req())
	if word(err) != WordTooBig {
		t.Fatalf("refused with %q", word(err))
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != "" {
		t.Errorf("pushed: %q", got)
	}
}

// P3-2: the bound is "the largest object a bundle may carry": an object of exactly the bound is accepted, one byte more is not.
func TestAnObjectOfExactlyTheBoundIsAccepted(t *testing.T) {
	for _, tc := range []struct {
		extra int
		ok    bool
	}{{0, true}, {1, false}} {
		t.Run(fmt.Sprint(tc.extra), func(t *testing.T) {
			r := newRig(t)
			commit(t, r.agent, "big.bin", strings.Repeat("x", 2048+tc.extra))
			c := r.cfg
			c.MaxObjectBytes = 2048
			r.pub.cfg = func() Config { return c }
			_, err := r.pub.Publish(context.Background(), r.req())
			if tc.ok != (err == nil) {
				t.Fatalf("%q", word(err))
			}
		})
	}
}

type busyBundler struct{}

func (busyBundler) Bundle(context.Context, workspace.ID, string, string, int64, func(string) error) (docker.BundleOutcome, error) {
	return 0, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
}
