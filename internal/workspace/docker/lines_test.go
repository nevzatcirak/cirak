package docker

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// CHANGED-LINES-2 (task #2573): the lines of an agent's own copy, read by a fixed git inside its container. The fake daemon runs the REAL git with the exact argv and environment the
// provider sends, on a hostile fake repository: every program its configuration, its attributes or its hooks name leaves a marker if it runs.

var hostilePrograms = []string{"fsmonitor", "hook", "extdiff", "textconv", "drivercmd", "pager", "difftool", "attrfile", "filter", "attrfilter", "own-clean", "own-process", "own-smudge", "own2-clean"}

type linesRig struct {
	*execRig
	work, marks string
}

func (r *linesRig) git(t *testing.T, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	c.Dir, c.Env = r.work, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + r.marks, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_SOURCE=" + emptyTree}
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

func (r *linesRig) write(t *testing.T, name, body string) {
	t.Helper()
	p := filepath.Join(r.work, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newLinesRig is a running workspace whose /work is a git repository: a commit that origin/HEAD names (where the work began), then the agent's commit and changes not committed.
func newLinesRig(t *testing.T) *linesRig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on this machine")
	}
	er := newExecRig(t, nil)
	r := &linesRig{execRig: er, work: filepath.Join(er.dir, string(wsA), "work"), marks: t.TempDir()}
	r.git(t, "init", "-q", "-b", "main")
	r.write(t, "a.txt", "one\ntwo\nthree\n")
	r.write(t, "bin.dat", "a\x00b")
	r.write(t, "doc/page.html", "<p>old</p>\n")
	if err := os.Symlink("/etc/hostname", filepath.Join(r.work, "tracked-link")); err != nil {
		t.Fatal(err)
	}
	r.git(t, "add", "-A")
	r.git(t, "commit", "-q", "-m", "base")
	r.git(t, "update-ref", "refs/remotes/origin/main", "HEAD")
	r.git(t, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	// the agent's work: one commit, then changes not committed, a new file, a new link to a file outside the repository
	r.write(t, "a.txt", "one\nTWO\nthree\n")
	r.git(t, "commit", "-q", "-am", "agent")
	r.write(t, "a.txt", "one\nTWO\nthree\nfour </pre><script>alert(1)</script>\x1b[31m\u202e\n")
	r.write(t, "bin.dat", "a\x00c")
	r.write(t, "new.txt", "brand new\n")
	if err := os.Symlink("/etc/passwd", filepath.Join(r.work, "new-link")); err != nil {
		t.Fatal(err)
	}
	r.hostile(t)
	r.d.Mu.Lock()
	r.d.GitExec = func(argv []string, dir string, env []string, so, se io.Writer) int {
		c := exec.Command(argv[0], argv[1:]...)
		c.Dir, c.Env, c.Stdout, c.Stderr = dir, append(append([]string{}, env...), "PATH="+os.Getenv("PATH"), "HOME="+r.marks), so, se
		if err := c.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				return ee.ExitCode()
			}
			return 127
		}
		return 0
	}
	r.d.Mu.Unlock()
	return r
}

// hostile gives the repository every program a configuration, the attributes and the hooks can name. Each writes its marker and prints a word that must never reach the lines.
func (r *linesRig) hostile(t *testing.T) {
	t.Helper()
	prog := func(name string) string {
		p := filepath.Join(r.marks, name+".sh")
		if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch "+filepath.Join(r.marks, "ran-"+name)+"\necho HOSTILE-"+name+"\ncat >/dev/null 2>&1\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	hooks := filepath.Join(r.marks, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"post-index-change", "pre-commit", "post-checkout", "reference-transaction", "fsmonitor-watchman"} {
		if err := os.Symlink(prog("hook"), filepath.Join(hooks, h)); err != nil {
			t.Fatal(err)
		}
	}
	attrFile := filepath.Join(r.marks, "attributes")
	if err := os.WriteFile(attrFile, []byte("* diff=attrfile filter=attrfilter\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"core.fsmonitor": prog("fsmonitor"), "core.hooksPath": hooks, "diff.external": prog("extdiff"), "diff.evil.textconv": prog("textconv"), "diff.evil.command": prog("drivercmd"),
		"diff.attrfile.textconv": prog("attrfile"), "core.attributesFile": attrFile, "core.pager": prog("pager"), "pager.diff": prog("pager"), "diff.tool": "evil",
		"difftool.evil.cmd": prog("difftool"), "filter.evil.clean": prog("filter"), "filter.evil.smudge": prog("filter"), "filter.attrfilter.clean": prog("attrfilter"), "color.ui": "always", "diff.noprefix": "true", "diff.relative": "true", "core.quotePath": "false", "core.bigFileThreshold": "1",
	} {
		r.git(t, "config", "--local", k, v)
	}
	r.write(t, ".gitattributes", "* diff=evil filter=evil\n")
}

func (r *linesRig) ran(t *testing.T) []string {
	t.Helper()
	var got []string
	for _, n := range hostilePrograms {
		if _, err := os.Stat(filepath.Join(r.marks, "ran-"+n)); err == nil {
			got = append(got, n)
		}
	}
	return got
}

func TestAgentLinesAreTheDiffOfTheWorkingTreeAgainstWhereTheWorkBeganAndNoProgramOfTheRepositoryRuns(t *testing.T) {
	r := newLinesRig(t)
	base := strings.TrimSpace(r.git(t, "rev-parse", "refs/remotes/origin/HEAD"))
	got := r.p.AgentLines(context.Background(), wsA, "/work", "a.txt")
	p := string(got.Patch)
	if got.Word != "" || got.Base != base || got.Cut || got.New {
		t.Fatalf("%+v\n%s", got, p)
	}
	for _, want := range []string{"--- a/a.txt\n+++ b/a.txt\n", "-two\n", "+TWO\n", "+four </pre><script>alert(1)</script>\x1b[31m\u202e\n"} {
		if !strings.Contains(p, want) {
			t.Errorf("the lines lack %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "HOSTILE") || strings.Contains(p, "\x1b[3") && !strings.Contains(p, "four") {
		t.Errorf("a program of the repository wrote the lines:\n%s", p)
	}
	if strings.Contains(p, "\x1b[1m") || strings.Contains(p, "\x1b[32m") {
		t.Errorf("colour despite color.ui=always:\n%q", p)
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("programs of the repository ran: %v", ran)
	}
	// the calls: the fixed program, WorkingDir the agent's directory, the closed environment, no stdin
	n := 0
	for _, b := range r.execBodies() {
		c := strs(b["Cmd"])
		if len(c) == 0 || c[0] != "git" {
			continue
		}
		n++
		if b["WorkingDir"] != "/work" || b["AttachStdin"] == true || strings.Join(strs(b["Env"]), " ") != strings.Join(linesGitEnv, " ") {
			t.Errorf("exec body %+v", b)
		}
		if c[len(c)-1] != ":(literal)a.txt" && c[1] != "--no-pager" {
			t.Errorf("argv %q", c)
		}
	}
	if n != 3 { // merge-base, the config's filter names (FIX-2814), diff
		t.Errorf("%d git calls, want 3", n)
	}
}

func TestAgentLinesOfANewFileAndALinkShowTheLinkNotWhatItPointsTo(t *testing.T) {
	r := newLinesRig(t)
	got := r.p.AgentLines(context.Background(), wsA, "/work", "new.txt")
	if got.Word != "" || !got.New || !strings.Contains(string(got.Patch), "+brand new\n") {
		t.Errorf("new file: %+v %s", got, got.Patch)
	}
	got = r.p.AgentLines(context.Background(), wsA, "/work", "new-link")
	if got.Word != "" || !strings.Contains(string(got.Patch), "+/etc/passwd") || strings.Contains(string(got.Patch), "root:") {
		t.Errorf("new link: %+v %q", got, got.Patch)
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("programs of the repository ran: %v", ran)
	}
}

func TestAgentLinesSayWhyThereAreNone(t *testing.T) {
	r := newLinesRig(t)
	ctx := context.Background()
	if got := r.p.AgentLines(ctx, wsA, "/work", "bin.dat"); got.Word != LinesBinary || len(got.Patch) != 0 {
		t.Errorf("binary: %+v", got)
	}
	if got := r.p.AgentLines(ctx, wsA, "/work", "doc/page.html"); got.Word != LinesNoChange {
		t.Errorf("unchanged: %+v", got)
	}
	if got := r.p.AgentLines(ctx, wsA, "/work", "missing.txt"); got.Word != LinesFailed { // FIX-2584: a path git lists neither as tracked nor as untracked is refused
		t.Errorf("missing: %+v", got)
	}
	for _, bad := range []string{"../etc/passwd", "a/../../x", "/etc/passwd", "a.txt\nb", "a\x00", "", "./a.txt", "doc//page.html", strings.Repeat("a", linesPathMax+1)} {
		if got := r.p.AgentLines(ctx, wsA, "/work", bad); got.Word != LinesFailed {
			t.Errorf("path %q: %+v", bad, got)
		}
	}
	for _, bad := range []string{"/", "/etc", "/work/../etc", "work", "/work/a/b"} {
		if got := r.p.AgentLines(ctx, wsA, bad, "a.txt"); got.Word != LinesFailed {
			t.Errorf("dir %q: %+v", bad, got)
		}
	}
	// a glob in a name is the name: ":(literal)" takes no magic, so "*.txt" is a missing file (refused), never the lines of a.txt
	if got := r.p.AgentLines(ctx, wsA, "/work", "*.txt"); got.Word != LinesFailed || len(got.Patch) != 0 {
		t.Errorf("a glob: %+v", got)
	}
	r.git(t, "update-ref", "-d", "refs/remotes/origin/main")
	if got := r.p.AgentLines(ctx, wsA, "/work", "a.txt"); got.Word != LinesNoBase {
		t.Errorf("no origin/HEAD: %+v", got)
	}
	r.d.Mu.Lock()
	r.d.GitExec = nil
	r.d.Mu.Unlock()
	if got := r.p.AgentLines(ctx, wsA, "/work", "a.txt"); got.Word != LinesNoGit {
		t.Errorf("no git: %+v", got)
	}
}

func TestAgentLinesAreCutAtTheBoundAtALine(t *testing.T) {
	r := newLinesRig(t)
	r.write(t, "big.txt", "")
	r.git(t, "add", "big.txt")
	r.write(t, "big.txt", strings.Repeat(strings.Repeat("x", 99)+"\n", 6000))
	got := r.p.AgentLines(context.Background(), wsA, "/work", "big.txt")
	if got.Word != "" || !got.Cut || len(got.Patch) > LinesPatchMax || !strings.HasSuffix(string(got.Patch), "\n") {
		t.Errorf("cut: word %q cut %v len %d", got.Word, got.Cut, len(got.Patch))
	}
}

func TestAgentLinesNeverStartAWorkspace(t *testing.T) {
	r := newLinesRig(t)
	ctx := context.Background()
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	before := len(r.execBodies())
	starts := r.d.Count("POST", "/containers/"+ContainerName(wsA)+"/start")
	if got := r.p.AgentLines(ctx, wsA, "/work", "a.txt"); got.Word != LinesStopped {
		t.Errorf("stopped: %+v", got)
	}
	if r.d.Count("POST", "/containers/"+ContainerName(wsA)+"/start") != starts || len(r.execBodies()) != before {
		t.Error("a read started the workspace or ran a call in it")
	}
	if got := r.p.AgentLines(ctx, workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"), "/work", "a.txt"); got.Word != LinesStopped {
		t.Errorf("no container: %+v", got)
	}
}

// The control: the same hostile repository read by a plain git diff (no override, no closed environment) runs the repository's programs, so the test above has teeth.
func TestAgentLinesHostileRepositoryControlAPlainDiffRunsItsPrograms(t *testing.T) {
	r := newLinesRig(t)
	base := strings.TrimSpace(r.git(t, "rev-parse", "refs/remotes/origin/HEAD"))
	c := exec.Command("git", "diff", base, "--", "a.txt")
	c.Dir, c.Env = r.work, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + r.marks}
	out, _ := c.CombinedOutput()
	ran := r.ran(t)
	t.Logf("a plain git diff ran %v", ran)
	for _, want := range []string{"fsmonitor", "drivercmd", "filter"} {
		found := false
		for _, g := range ran {
			found = found || g == want
		}
		if !found {
			t.Errorf("the control did not run %s (%v): %s", want, ran, out)
		}
	}
}

// A read writes nothing in the agent's repository: git diff would refresh the index's stat data and write it back; GIT_OPTIONAL_LOCKS=0 keeps it from taking the lock.
func TestAgentLinesWriteNothingInTheRepository(t *testing.T) {
	r := newLinesRig(t)
	idx := filepath.Join(r.work, ".git", "index")
	r.write(t, "doc/page.html", "<p>old</p>\n") // the same bytes, a new modification time: the index's stat data is stale
	// FLAKE-AGENT-LINES: stale for certain. The rewrite above is within the file system's clock tick of the commit on a quiet machine (the stat data then matches and the test could not fail), and
	// outside it on a loaded one (it failed in about one run in eight under -race with load). git 2.43's `git diff` refreshes the index and rewrites it even with GIT_OPTIONAL_LOCKS=0.
	old := time.Now().Add(-48 * time.Hour)
	for _, n := range []string{"doc/page.html", "a.txt"} {
		if err := os.Chtimes(filepath.Join(r.work, n), old, old); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.ReadFile(idx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a.txt", "doc/page.html", "new.txt"} {
		_ = r.p.AgentLines(context.Background(), wsA, "/work", p)
	}
	after, err := os.ReadFile(idx)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a read rewrote the agent's index")
	}
}

// FIX-2584 P2-1 (task #2596, R2584-A): `git diff --no-index` follows a link in a DIRECTORY part of the path, so a file git does not track is shown only when git itself lists
// it as untracked (git never goes into a link). A path through a link to a directory of the copy's parent, through a link to an absolute path, or through a tracked link, and
// a `..` that leads out, are refused with the copy's "could not be read" words; nothing beyond the link is ever read.
func TestAgentLinesNeverFollowALinkInADirectoryOfThePath(t *testing.T) {
	r := newLinesRig(t)
	outside := filepath.Join(r.dir, string(wsA), "secretdir") // beside /work, never inside it
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "passwd"), []byte("outside secret line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"linkdir": "../secretdir", "absdir": outside, "tracked-dirlink": "../secretdir"} {
		if err := os.Symlink(target, filepath.Join(r.work, link)); err != nil {
			t.Fatal(err)
		}
	}
	r.git(t, "add", "tracked-dirlink")
	r.git(t, "commit", "-q", "-m", "a tracked link to a directory")
	r.write(t, "sub/real.txt", "a real new file\n")
	ctx := context.Background()
	for _, p := range []string{"linkdir/passwd", "absdir/passwd", "tracked-dirlink/passwd", "sub/../../secretdir/passwd"} {
		got := r.p.AgentLines(ctx, wsA, "/work", p)
		if got.Word != LinesFailed || len(got.Patch) != 0 || got.New {
			t.Errorf("%s: %+v %q", p, got, got.Patch)
		}
	}
	// the control: a new file in a real directory is still shown, and the same file through no link at all
	if got := r.p.AgentLines(ctx, wsA, "/work", "sub/real.txt"); got.Word != "" || !got.New || !strings.Contains(string(got.Patch), "+a real new file\n") {
		t.Errorf("a new file in a real directory: %+v", got)
	}
	for _, b := range r.execBodies() {
		if c := strs(b["Cmd"]); len(c) > 0 && c[0] == "git" && strings.Contains(strings.Join(c, " "), "--no-index") && strings.Contains(c[len(c)-1], "passwd") {
			t.Errorf("a --no-index call was made for a path through a link: %q", c)
		}
	}
}

// FIX-2814 P2-1 (A's #2827; it was FIX-2584 P3-1's documented residual): a filter named by the agent's OWN .git/info/attributes (git reads that file whatever GIT_ATTR_SOURCE says) with a
// program in its .git/config would run in git's stale-stat compare, in `diff-index -p`, in the list's `status` and `diff-index --numstat` and in WORK-STATE's `status`. Every read now first asks
// the config for the names of the filters (a call that runs none) and then gives each one an empty clean, smudge and process on the command line. No program runs.
func (r *linesRig) ownFilters(t *testing.T) {
	t.Helper()
	for _, n := range []string{"clean", "process", "smudge"} {
		prog := filepath.Join(r.marks, "own-"+n+".sh")
		if err := os.WriteFile(prog, []byte("#!/bin/sh\ntouch "+filepath.Join(r.marks, "ran-own-"+n)+"\ncat\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		r.git(t, "config", "--local", "filter.own."+n, prog)
	}
	prog := filepath.Join(r.marks, "own2-clean.sh") // a filter with a clean only: git prefers a process, so this is the one that shows the clean command
	if err := os.WriteFile(prog, []byte("#!/bin/sh\ntouch "+filepath.Join(r.marks, "ran-own2-clean")+"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.git(t, "config", "--local", "filter.own2.clean", prog)
	attrs := "a.txt filter=own\nnew.txt filter=own\nbin.dat filter=own2\n"
	if err := os.WriteFile(filepath.Join(r.work, ".git", "info", "attributes"), []byte(attrs), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAgentLinesDoesNotRunAFilterOfTheAgentsOwnConfig(t *testing.T) {
	r := newLinesRig(t)
	r.ownFilters(t)
	got := r.p.AgentLines(context.Background(), wsA, "/work", "a.txt")
	if got.Word != "" || !strings.Contains(string(got.Patch), "+TWO\n") {
		t.Errorf("the lines: %+v", got)
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("programs of the repository ran: %v", ran)
	}
	r.p.AgentLines(context.Background(), wsA, "/work", "bin.dat") // the clean-only filter's file
	if got := r.p.AgentLines(context.Background(), wsA, "/work", "new.txt"); got.Word != "" || !got.New {
		t.Errorf("an untracked file: %+v", got)
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("programs ran for an untracked file: %v", ran)
	}
}

func TestTheDiffListAndTheWorkReadDoNotRunAFilterOfTheAgentsOwnConfig(t *testing.T) {
	r := newLinesRig(t)
	r.ownFilters(t)
	l := r.p.AgentDiffList(context.Background(), wsA, "/work")
	if l.Word != "" || len(l.Files) == 0 {
		t.Fatalf("the list: %+v", l)
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("the list ran: %v", ran)
	}
	if _, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true); !ok {
		t.Fatal("the work read did not answer")
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("the work read ran: %v", ran)
	}
}

func TestTheFiltersOfTheConfigAreNamedFromItsOwnAnswerAndBounded(t *testing.T) {
	got, ok := filterClosing([]byte("filter.own.clean\x00filter.own.smudge\x00filter.a.b.process\x00"))
	want := []string{"-c", "filter.own.clean=", "-c", "filter.own.smudge=", "-c", "filter.a.b.process="}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("%q %v", got, ok)
	}
	if got, ok := filterClosing(nil); !ok || len(got) != 0 {
		t.Errorf("none: %q %v", got, ok)
	}
	for name, in := range map[string]string{
		"an equals sign in the name": "filter.we=ird.clean\x00",
		"a line break":               "filter.a\nb.clean\x00",
		"not a filter key":           "core.pager\x00",
		"no variable":                "filter.own\x00",
		"too many":                   manyFilters(filterNamesMax + 1),
	} {
		if got, ok := filterClosing([]byte(in)); ok {
			t.Errorf("%s: closed with %q", name, got)
		}
	}
	if _, ok := filterClosing([]byte(manyFilters(filterNamesMax))); !ok {
		t.Error("the bound itself is refused")
	}
}

func manyFilters(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString("filter.f" + strconv.Itoa(i) + ".clean\x00")
	}
	return b.String()
}

// a name git would take for two keys (or none) on the command line cannot be closed: the read says it could not be made, and nothing runs
func TestAFilterNameThatCannotBeClosedMakesTheReadSayItCouldNotBeMade(t *testing.T) {
	r := newLinesRig(t)
	r.ownFilters(t)
	r.git(t, "config", "--local", "filter.we=ird.clean", "true")
	if got := r.p.AgentLines(context.Background(), wsA, "/work", "a.txt"); got.Word != LinesFailed {
		t.Errorf("%+v", got)
	}
	if l := r.p.AgentDiffList(context.Background(), wsA, "/work"); l.Word != LinesFailed {
		t.Errorf("%+v", l)
	}
	// WORK-STATE closes the drivers by its own rule (FIX-2809: workFilterOff); a name it cannot close is a read that goes on with the files "not known", and nothing ran
	if w, ok := r.p.AgentWork(context.Background(), wsA, "/work", "", true); !ok || w.Files.Known {
		t.Errorf("the work read: %v, files known %v", ok, w.Files.Known)
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("ran: %v", ran)
	}
}

// a config whose filter names are more than the small answer holds is cut by the Bridge: the names it did not get cannot be closed, so the read is not made (never closed with the first few).
// Each key is 512 bytes with its NUL (the answer is cut after the eighth), so the cut falls between two keys and the first eight would pass for a whole answer.
func TestACutAnswerOfTheFilterNamesMakesTheReadSayItCouldNotBeMade(t *testing.T) {
	r := newLinesRig(t)
	for i := 0; i < 20; i++ { // 20 long names: over the 4 KiB the Bridge keeps, and each alone under the bound of keys
		r.git(t, "config", "--local", "filter."+strings.Repeat("n", 494)+strconv.Itoa(1000+i)+".clean", "true")
	}
	r.ownFilters(t) // the program that marks is named last
	if got := r.p.AgentLines(context.Background(), wsA, "/work", "a.txt"); got.Word != LinesFailed {
		t.Errorf("%+v", got)
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("ran: %v", ran)
	}
}

// the answer of the config's question, case by case: only a whole answer of names that can be given closes; everything else is a word
func TestTheAnswerOfTheFilterNamesIsClosedOnlyWhenWhole(t *testing.T) {
	whole := []byte("filter.a.clean\x00filter.a.process\x00")
	for name, c := range map[string]struct {
		out  []byte
		code int
		over bool
		err  error
		args int
		word string
	}{
		"whole":                     {whole, 0, false, nil, 4, ""},
		"no key":                    {nil, 1, false, nil, 0, ""},
		"cut at the bound":          {whole, 0, true, nil, 0, LinesFailed}, // a cut that falls between two names looks whole: it is not
		"the call failed":           {nil, 0, false, errors.New("x"), 0, LinesFailed},
		"no git":                    {nil, 127, false, nil, 0, LinesNoGit},
		"git not executable":        {nil, 126, false, nil, 0, LinesNoGit},
		"git says an error":         {whole, 2, false, nil, 0, LinesFailed},
		"a name that cannot be set": {[]byte("filter.a=b.clean\x00"), 0, false, nil, 0, LinesFailed},
	} {
		args, word := closingOfAnswer(c.out, c.code, c.over, c.err)
		if len(args) != c.args || word != c.word {
			t.Errorf("%s: %q %q", name, args, word)
		}
	}
}
