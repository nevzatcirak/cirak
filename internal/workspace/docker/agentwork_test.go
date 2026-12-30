package docker

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/workstate"
)

// WORK-STATE (task #2725): the fake daemon runs the real git with the exact argv and environment of the provider, on the hostile repository of the lines tests: no program of it may run, and
// what the agent's copy says is cleaned.

func TestAgentWorkSaysWhatIsNotCommittedWhatWasCommittedAndWhereAndRunsNoProgramOfTheRepository(t *testing.T) {
	r := newLinesRig(t)
	w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "")
	if !ok || w.Repo != workstate.RepoOK || w.Branch != "main" || w.Detached || w.NoCommit || w.Rebase || w.NoBase {
		t.Fatalf("%v %+v", ok, w)
	}
	// a.txt and bin.dat changed, new.txt, new-link and .gitattributes are new
	if !w.Files.Known || w.Files.Count != 5 || len(w.Files.Names) != workstate.MaxNames {
		t.Errorf("files: %+v", w.Files)
	}
	if !w.Commits.Known || w.Commits.Count != 1 || len(w.Commits.Titles) != 1 || w.Commits.Titles[0] != "agent" {
		t.Errorf("commits: %+v", w.Commits)
	}
	if w.Pub != workstate.PubNever || w.Head != strings.TrimSpace(r.git(t, "rev-parse", "HEAD")) {
		t.Errorf("pub %q head %q", w.Pub, w.Head)
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("programs of the repository ran: %v", ran)
	}
	for _, b := range r.execBodies() {
		c := strs(b["Cmd"])
		if len(c) == 0 || c[0] != "git" {
			continue
		}
		if b["WorkingDir"] != "/work" || b["AttachStdin"] == true || strings.Join(strs(b["Env"]), " ") != strings.Join(linesGitEnv, " ") || c[1] != "--no-pager" {
			t.Errorf("exec body %+v", b)
		}
	}
}

func TestAgentWorkComparesTheHeadWithThePublishedCommit(t *testing.T) {
	r := newLinesRig(t)
	head := strings.TrimSpace(r.git(t, "rev-parse", "HEAD"))
	base := strings.TrimSpace(r.git(t, "rev-parse", "refs/remotes/origin/HEAD"))
	for _, c := range []struct {
		name, pub, want string
		ahead           int
	}{
		{"never", "", workstate.PubNever, 0},
		{"same", head, workstate.PubSame, 0},
		{"one behind", base, workstate.PubAhead, 1},
		{"not in the history", strings.Repeat("1", 40), workstate.PubDiverge, 0},
		{"not a commit name", "main", workstate.PubUnknown, 0},
	} {
		w, ok := r.p.AgentWork(context.Background(), wsA, "/work", c.pub)
		if !ok || w.Pub != c.want || w.Ahead != c.ahead {
			t.Errorf("%s: %v pub %q ahead %d", c.name, ok, w.Pub, w.Ahead)
		}
	}
	// a rewritten history: the published commit is a commit of another line
	other := strings.TrimSpace(r.git(t, "commit-tree", base+"^{tree}", "-p", base, "-m", "other line"))
	if w, _ := r.p.AgentWork(context.Background(), wsA, "/work", other); w.Pub != workstate.PubDiverge {
		t.Errorf("a commit of another line: %q", w.Pub)
	}
}

func TestAgentWorkSaysNotKnownForADetachedHeadNoCommitNoBaseARebaseAndAFolderThatIsNotARepository(t *testing.T) {
	r := newLinesRig(t)
	r.git(t, "checkout", "-q", "--detach")
	w, _ := r.p.AgentWork(context.Background(), wsA, "/work", "")
	if !w.Detached || w.Branch != "" || w.Commits.Known || !strings.Contains(w.CommitsSentence(), "not on a branch") {
		t.Errorf("detached: %+v", w)
	}
	r.git(t, "checkout", "-q", "main")
	r.git(t, "update-ref", "-d", "refs/remotes/origin/main")
	r.git(t, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	if w, _ = r.p.AgentWork(context.Background(), wsA, "/work", ""); !w.NoBase || w.Commits.Known || !strings.Contains(w.CommitsSentence(), "where the work began") {
		t.Errorf("no base: %+v", w)
	}
	r.git(t, "update-ref", "REBASE_HEAD", "HEAD")
	if w, _ = r.p.AgentWork(context.Background(), wsA, "/work", ""); !w.Rebase || w.Commits.Known {
		t.Errorf("rebase: %+v", w)
	}
	// a folder that is not a repository, one inside another repository, and one with no commit yet
	sub := filepath.Join(r.work, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if w, ok := r.p.AgentWork(context.Background(), wsA, "/work/sub", ""); !ok || w.Repo != workstate.RepoNested {
		t.Errorf("inside: %v %+v", ok, w)
	}
	if err := os.RemoveAll(filepath.Join(r.work, ".git")); err != nil {
		t.Fatal(err)
	}
	if w, ok := r.p.AgentWork(context.Background(), wsA, "/work", ""); !ok || w.Repo != workstate.RepoNone || !strings.Contains(w.FilesSentence(), "no repository") {
		t.Errorf("none: %v %+v", ok, w)
	}
	r.git(t, "init", "-q", "-b", "main")
	if w, _ := r.p.AgentWork(context.Background(), wsA, "/work", ""); !w.NoCommit || w.Head != "" || w.CommitsSentence() != "No commit yet." {
		t.Errorf("no commit: %+v", w)
	}
}

func TestAgentWorkNeverStartsAWorkspaceAndRefusesAFolderThatIsNotAnAgents(t *testing.T) {
	r := newLinesRig(t)
	for _, d := range []string{"/", "/etc", "/work/..", "/work/a/b", "work", ""} {
		if _, ok := r.p.AgentWork(context.Background(), wsA, d, ""); ok {
			t.Errorf("%q is read", d)
		}
	}
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	before := len(r.execBodies())
	if _, ok := r.p.AgentWork(context.Background(), wsA, "/work", ""); ok {
		t.Error("a stopped workspace is read")
	}
	if n := len(r.execBodies()); n != before {
		t.Errorf("%d calls were made into a container that is not running", n-before)
	}
}

func TestAStopAsksOnceKeepsTheAnswerWithItsTimeAndNeverFailsBecauseOfIt(t *testing.T) {
	r := newLinesRig(t)
	at := time.Now().Add(time.Hour).UTC().Truncate(time.Second) // a fixed clock after the workspace was made
	r.p.cfg.Now = func() time.Time { return at }
	asked := 0
	r.p.cfg.WorkDirs = func(context.Context, workspace.ID) []string { asked++; return []string{"/work", "/work/none"} }
	head := strings.TrimSpace(r.git(t, "rev-parse", "HEAD"))
	r.p.cfg.PublishedCommit = func(_ workspace.ID, dir string) string { return head }
	if _, _, ok := r.p.StoppedWork(wsA, "/work"); ok {
		t.Fatal("a record before any stop")
	}
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	w, when, ok := r.p.StoppedWork(wsA, "/work")
	if !ok || !when.Equal(at) || asked != 1 || w.Repo != workstate.RepoOK || w.Files.Count != 5 || w.Commits.Count != 1 || w.Pub != workstate.PubSame {
		t.Fatalf("%v %v asked %d %+v", ok, when, asked, w)
	}
	if st, err := os.Stat(filepath.Join(r.p.cfg.StateDir, string(wsA), workstate.FileName)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the record: %v %v", st, err)
	}
	// the next stop reads nothing of a stopped container: the record of the older stop is gone, not shown as this one's
	r.p.snapshotWork(context.Background(), wsA)
	if _, _, ok := r.p.StoppedWork(wsA, "/work"); ok {
		t.Error("the record of an older stop is kept")
	}
}

func TestAStopWithoutASourceOfFoldersReadsNothingAndIsAsBefore(t *testing.T) {
	r2 := newLinesRig(t)
	if err := r2.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := r2.p.StoppedWork(wsA, "/work"); ok {
		t.Error("a record without a source of folders")
	}
}

// A stop never waits for the read longer than its bound and never fails because of it: a read that hangs ends with the bound, the stop goes on, and nothing is kept.
func TestAStopDoesNotWaitForAReadThatHangsAndDoesNotFail(t *testing.T) {
	r := newLinesRig(t)
	old := workStopWait
	workStopWait = 150 * time.Millisecond
	defer func() { workStopWait = old }()
	r.p.cfg.WorkDirs = func(ctx context.Context, _ workspace.ID) []string { <-ctx.Done(); return []string{"/work"} }
	start := time.Now()
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("the stop waited %v", d)
	}
	if _, _, ok := r.p.StoppedWork(wsA, "/work"); ok {
		t.Error("a read that did not end is kept")
	}
	if st, err := r.p.Status(context.Background(), wsA); err != nil || st != workspace.StatusStopped {
		t.Errorf("status %v %v", st, err)
	}
}

// An image without git answers 127 to every call: the word is "no git", never "no repository".
func TestAgentWorkSaysNoGitForAnImageWithoutIt(t *testing.T) {
	r := newLinesRig(t)
	r.d.Mu.Lock()
	r.d.GitExec = func([]string, string, []string, io.Writer, io.Writer) int { return 127 }
	r.d.Mu.Unlock()
	w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "")
	if !ok || w.Repo != workstate.RepoNoGit || !strings.Contains(w.FilesSentence(), "no git") || !strings.Contains(w.BranchSentence(), "Not known") {
		t.Errorf("%v %+v", ok, w)
	}
}
