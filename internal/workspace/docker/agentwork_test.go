package docker

import (
	"context"
	"fmt"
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
	w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true)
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
		{"an object this copy does not have", strings.Repeat("1", 40), workstate.PubUnknown, 0}, // merge-base answers 128: the copy cannot say, which is not "rewritten"
		{"not a commit name", "main", workstate.PubUnknown, 0},
	} {
		w, ok := r.p.AgentWork(context.Background(), wsA, "/work", c.pub, true)
		if !ok || w.Pub != c.want || w.Ahead != c.ahead {
			t.Errorf("%s: %v pub %q ahead %d", c.name, ok, w.Pub, w.Ahead)
		}
	}
	// a rewritten history: the published commit is a commit of another line
	other := strings.TrimSpace(r.git(t, "commit-tree", base+"^{tree}", "-p", base, "-m", "other line"))
	if w, _ := r.p.AgentWork(context.Background(), wsA, "/work", other, true); w.Pub != workstate.PubDiverge {
		t.Errorf("a commit of another line: %q", w.Pub)
	}
}

func TestAgentWorkSaysNotKnownForADetachedHeadNoCommitNoBaseARebaseAndAFolderThatIsNotARepository(t *testing.T) {
	r := newLinesRig(t)
	r.git(t, "checkout", "-q", "--detach")
	w, _ := r.p.AgentWork(context.Background(), wsA, "/work", "", true)
	if !w.Detached || w.Branch != "" || w.Commits.Known || !strings.Contains(w.CommitsSentence(), "not on a branch") {
		t.Errorf("detached: %+v", w)
	}
	r.git(t, "checkout", "-q", "main")
	r.git(t, "update-ref", "-d", "refs/remotes/origin/main")
	r.git(t, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	if w, _ = r.p.AgentWork(context.Background(), wsA, "/work", "", true); !w.NoBase || w.Commits.Known || !strings.Contains(w.CommitsSentence(), "where the work began") {
		t.Errorf("no base: %+v", w)
	}
	r.git(t, "update-ref", "REBASE_HEAD", "HEAD")
	if w, _ = r.p.AgentWork(context.Background(), wsA, "/work", "", true); !w.Rebase || w.Commits.Known {
		t.Errorf("rebase: %+v", w)
	}
	// a folder that is not a repository, one inside another repository, and one with no commit yet
	sub := filepath.Join(r.work, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if w, ok := r.p.AgentWork(context.Background(), wsA, "/work/sub", "", true); !ok || w.Repo != workstate.RepoNested {
		t.Errorf("inside: %v %+v", ok, w)
	}
	if err := os.RemoveAll(filepath.Join(r.work, ".git")); err != nil {
		t.Fatal(err)
	}
	if w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true); !ok || w.Repo != workstate.RepoNone || !strings.Contains(w.FilesSentence(), "no repository") {
		t.Errorf("none: %v %+v", ok, w)
	}
	r.git(t, "init", "-q", "-b", "main")
	if w, _ := r.p.AgentWork(context.Background(), wsA, "/work", "", true); !w.NoCommit || w.Head != "" || w.CommitsSentence() != "No commit yet." {
		t.Errorf("no commit: %+v", w)
	}
}

func TestAgentWorkNeverStartsAWorkspaceAndRefusesAFolderThatIsNotAnAgents(t *testing.T) {
	r := newLinesRig(t)
	for _, d := range []string{"/", "/etc", "/work/..", "/work/a/b", "work", ""} {
		if _, ok := r.p.AgentWork(context.Background(), wsA, d, "", true); ok {
			t.Errorf("%q is read", d)
		}
	}
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	before := len(r.execBodies())
	if _, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true); ok {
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
	r.p.cfg.PublishedCommit = func(_ workspace.ID, dir string) (string, bool) { return head, true }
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
	w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true)
	if !ok || w.Repo != workstate.RepoNoGit || !strings.Contains(w.FilesSentence(), "no git") || !strings.Contains(w.BranchSentence(), "Not known") {
		t.Errorf("%v %+v", ok, w)
	}
}

// FIX-2809 P2-1: the repository's own .git/info/attributes names a filter driver (a clean, a process, one that is required) and its .git/config defines it; git reads info/attributes whatever
// GIT_ATTR_SOURCE and core.attributesFile say, and `status` runs the driver on a file whose stat data is stale and whose size is the same. The read must run none of them. The window: the list of
// drivers and the `status` are two calls, so a driver that the agent adds to its repository BETWEEN them is not closed (the agent's own power over its own copy, the same class as AgentLines'
// residual); the name of this test says "when the read begins" for that reason.
func TestAgentWorkRunsNoFilterDriverThatTheRepositoryNamesWhenTheReadBeginsEvenOnAStaleFileOfTheSameSize(t *testing.T) {
	r := newLinesRig(t)
	prog := func(name string) string {
		p := filepath.Join(r.marks, name+".sh")
		if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch "+filepath.Join(r.marks, "ran-"+name)+"\ncat\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	r.git(t, "config", "--local", "filter.infoclean.clean", prog("infoclean"))
	r.git(t, "config", "--local", "filter.infoclean.required", "true")
	r.git(t, "config", "--local", "filter.infoproc.process", prog("infoproc"))
	r.git(t, "config", "--local", "filter.dotted.name.clean", prog("dottedclean"))
	inc := filepath.Join(r.marks, "included.cfg") // a driver defined in a file the repository's configuration includes
	if err := os.WriteFile(inc, []byte("[filter \"viainclude\"]\n\tclean = "+prog("viainclude")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.git(t, "config", "--local", "include.path", inc)
	for _, f := range []string{"s1.txt", "s2.txt"} { // committed files, one driver each
		r.write(t, f, "same size\n")
	}
	quiet := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.attributesFile=/dev/null", "-c", "filter.evil.clean=", "-c", "filter.attrfilter.clean=", "-c", "core.fsmonitor=false"} // the test's own add and commit run none of the rig's programs
	r.git(t, append(append([]string{}, quiet...), "add", "s1.txt", "s2.txt")...)
	r.git(t, append(append([]string{}, quiet...), "commit", "-q", "-m", "two more")...)
	if err := os.WriteFile(filepath.Join(r.work, ".git", "info", "attributes"), []byte("doc/page.html filter=infoclean\nbin.dat filter=infoproc\ns1.txt filter=dotted.name\ns2.txt filter=viainclude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Hour)
	for _, f := range []string{"doc/page.html", "s1.txt", "s2.txt"} { // the same bytes, a new modification time: the index's stat data is stale
		if err := os.Chtimes(filepath.Join(r.work, f), later, later); err != nil {
			t.Fatal(err)
		}
	}
	w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true)
	if !ok || w.Repo != workstate.RepoOK || !w.Files.Known || w.Files.Count != 5 {
		t.Fatalf("%v %+v", ok, w)
	}
	for _, n := range []string{"infoclean", "infoproc", "dottedclean", "viainclude"} {
		if _, err := os.Stat(filepath.Join(r.marks, "ran-"+n)); err == nil {
			t.Errorf("the filter driver %q of the repository ran", n)
		}
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("programs of the repository ran: %v", ran)
	}
}

// A driver whose name is not of a closed shape cannot be passed on safely: the files are "not known", and nothing ran.
func TestAgentWorkRefusesTheReadOfFilesWhenADriverNameIsNotOfAClosedShape(t *testing.T) {
	r := newLinesRig(t)
	p := filepath.Join(r.marks, "weird.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch "+filepath.Join(r.marks, "ran-weird")+"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"has space", "semi;colon", "quote\"d", strings.Repeat("a", 65)} {
		r.git(t, "config", "--local", "filter."+name+".clean", p)
	}
	w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true)
	if !ok || w.Repo != workstate.RepoOK || w.Files.Known {
		t.Errorf("%v %+v", ok, w)
	}
	if _, err := os.Stat(filepath.Join(r.marks, "ran-weird")); err == nil {
		t.Error("a driver ran")
	}
}

// FIX-2809 P2-2: a record that could not be read, or nobody to ask, is "not known", never "never published".
func TestAgentWorkSaysNotKnownForARecordThatWasNotReadAndNeverPublishedOnlyForOneThatWas(t *testing.T) {
	r := newLinesRig(t)
	if w, _ := r.p.AgentWork(context.Background(), wsA, "/work", "", false); w.Pub != workstate.PubUnknown || w.GitHubSentence() != "Not known" {
		t.Errorf("a record that was not read: %q", w.Pub)
	}
	if w, _ := r.p.AgentWork(context.Background(), wsA, "/work", "", true); w.Pub != workstate.PubNever {
		t.Errorf("a record that was read and holds nothing: %q", w.Pub)
	}
	head := strings.TrimSpace(r.git(t, "rev-parse", "HEAD"))
	if w, _ := r.p.AgentWork(context.Background(), wsA, "/work", head, false); w.Pub != workstate.PubUnknown {
		t.Errorf("a commit with a record that was not read: %q", w.Pub)
	}
	// a stop with no hook, and with a hook whose record could not be read, keeps "not known"
	r.p.cfg.WorkDirs = func(context.Context, workspace.ID) []string { return []string{"/work"} }
	for name, hook := range map[string]func(workspace.ID, string) (string, bool){"no hook": nil, "unread": func(workspace.ID, string) (string, bool) { return head, false }, "never": func(workspace.ID, string) (string, bool) { return "", true }} {
		r.p.cfg.PublishedCommit = hook
		r.p.snapshotWork(context.Background(), wsA)
		w, _, ok := r.p.StoppedWork(wsA, "/work")
		want := workstate.PubUnknown
		if name == "never" {
			want = workstate.PubNever
		}
		if !ok || w.Pub != want {
			t.Errorf("%s: %v %q", name, ok, w.Pub)
		}
	}
}

// FIX-2809 P2-3: a `status` answer cut at its bound is "many", not "more than 9999".
func TestAgentWorkSaysManyForAStatusCutAtItsBoundAndNotMoreThanNineThousand(t *testing.T) {
	r := newLinesRig(t)
	long := strings.Repeat("x", 70)
	for i := 0; i < 300; i++ { // 300 x 80 bytes is more than the 16 KiB of the bound
		r.write(t, fmt.Sprintf("many/%s%03d", long, i), "x\n")
	}
	w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true)
	if !ok || !w.Files.Known || !w.Files.Cut || w.Files.Many || w.Files.Count >= workstate.MaxCount {
		t.Fatalf("%v %+v", ok, w.Files)
	}
	if got := w.FilesSentence(); !strings.HasPrefix(got, "many files are not committed") || strings.Contains(got, "9999") {
		t.Error(got)
	}
}

// FIX-2809 P3-4: an untracked directory is counted by its files, not as one entry.
func TestAgentWorkCountsTheFilesOfAnUntrackedDirectory(t *testing.T) {
	r := newLinesRig(t)
	for i := 0; i < 4; i++ {
		r.write(t, fmt.Sprintf("newdir/f%d.txt", i), "x\n")
	}
	w, _ := r.p.AgentWork(context.Background(), wsA, "/work", "", true)
	if !w.Files.Known || w.Files.Count != 9 { // the five of the rig and the four of the directory
		t.Errorf("%+v", w.Files)
	}
}

// A listing of the drivers that fails (any exit but "no key") is not "no driver": the files are not read, and `status` is never asked.
func TestAgentWorkDoesNotReadTheFilesWhenTheListOfDriversFails(t *testing.T) {
	r := newLinesRig(t)
	r.d.Mu.Lock()
	real := r.d.GitExec
	status := 0
	r.d.GitExec = func(argv []string, dir string, env []string, so, se io.Writer) int {
		for _, a := range argv {
			if a == "--get-regexp" {
				return 3
			}
			if a == "status" {
				status++
			}
		}
		return real(argv, dir, env, so, se)
	}
	r.d.Mu.Unlock()
	w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true)
	if !ok || w.Repo != workstate.RepoOK || w.Files.Known || status != 0 {
		t.Errorf("%v %+v status asked %d", ok, w.Files, status)
	}
}

// FIX-2809 P3-1: the bound of drivers at its edge: 32 distinct drivers are closed and the files are known, 33 are not a repository the read goes on with ("not known"), and nothing ran.
func TestAgentWorkClosesThirtyTwoDriversAndRefusesThirtyThree(t *testing.T) {
	for _, c := range []struct {
		n    int
		want bool
	}{{32, true}, {33, false}} {
		r := newLinesRig(t)
		have := map[string]bool{} // the rig's own repository already defines a few drivers: the bound is of all of them
		for _, k := range strings.Split(strings.TrimSpace(r.git(t, "config", "--local", "--name-only", "--get-regexp", `^filter\.`)), "\n") {
			if i := strings.LastIndex(k, "."); i > len("filter.") {
				have[k[len("filter."):i]] = true
			}
		}
		p := filepath.Join(r.marks, "d.sh")
		if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch "+filepath.Join(r.marks, "ran-d")+"\ncat\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < c.n-len(have); i++ {
			r.git(t, "config", "--local", fmt.Sprintf("filter.d%02d.clean", i), p)
		}
		w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true)
		if !ok || w.Repo != workstate.RepoOK || w.Files.Known != c.want {
			t.Errorf("%d drivers: files known = %v, want %v (%v %+v)", c.n, w.Files.Known, c.want, ok, w)
		}
		if _, err := os.Stat(filepath.Join(r.marks, "ran-d")); err == nil {
			t.Errorf("%d drivers: one ran", c.n)
		}
	}
}
