package projects

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// ADR-033 A1 (WP5): the refresh of the Bridge's clone before the first seed.

type refreshRig struct {
	h    *harness
	rem  Remote
	dest string
	r    *Refresher
	run  *fakeRunner
	now  time.Time
}

func newRefreshRig(t *testing.T) *refreshRig {
	t.Helper()
	h := newHarness(t)
	rem := shyntr(t, "shyntr")
	dest := filepath.Join(h.cfg.CloneRoot, "shyntr")
	makeClone(t, dest, rem.URL())
	if err := os.WriteFile(filepath.Join(dest, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := &fakeRunner{fn: func(context.Context, RunSpec) (RunResult, error) { return RunResult{}, nil }}
	r := NewRefresher(h.cfg, run)
	r.poll = 5 * time.Millisecond
	now := time.Unix(1_800_000_000, 0)
	r.now = func() time.Time { return now }
	// the clone is two days old
	old := now.Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(dest, ".git", "HEAD"), old, old); err != nil {
		t.Fatal(err)
	}
	return &refreshRig{h: h, rem: rem, dest: dest, r: r, run: run, now: now}
}

func wantRefreshReason(t *testing.T, err *Error, reason string) {
	t.Helper()
	if err == nil || err.Reason != reason {
		t.Fatalf("got %v, want reason %s", err, reason)
	}
}

// The fetch's argv, element by element: the built URL (never one read from the clone), https only, no hook, no submodule, nothing run in the clone's working tree.
func TestTheRefreshArgvIsTheHardenedFetchOfTheRecordedOrigin(t *testing.T) {
	rem := shyntr(t, "shyntr")
	got := RefreshArgv(rem, helperPath, "/clones/shyntr/.git", "main")
	want := []string{"git",
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "credential.helper=",
		"-c", "credential.https://github.com/shyntr.helper=" + helperPath,
		"-c", "credential.useHttpPath=true", "-c", "transfer.fsckObjects=true", "-c", "fetch.fsckObjects=true", "-c", "http.followRedirects=false",
		"-c", "fetch.recurseSubmodules=false", "-c", "submodule.recurse=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.logAllRefUpdates=false",
		"--git-dir=/clones/shyntr/.git",
		"fetch", "--no-tags", "--no-recurse-submodules", "--update-head-ok", "--",
		"https://github.com/shyntr/shyntr.git", "+HEAD:refs/heads/main", "+HEAD:refs/remotes/origin/main"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv\n got %q\nwant %q", got, want)
	}
	if noHelper := RefreshArgv(rem, "", "/g", "main"); strings.Contains(strings.Join(noHelper, " "), "credential.https://") {
		t.Error("a helper scope without a helper")
	}
}

func TestARefreshRunsOnceInTheClosedEnvironmentAndRecordsItsTime(t *testing.T) {
	g := newRefreshRig(t)
	age, err := g.r.Refresh(context.Background(), "shyntr", g.rem)
	if err != nil || age != 0 {
		t.Fatalf("%v %v", age, err)
	}
	if len(g.run.calls) != 1 {
		t.Fatalf("%d runs", len(g.run.calls))
	}
	c := g.run.calls[0]
	if !reflect.DeepEqual(c.Argv, RefreshArgv(g.rem, helperPath, filepath.Join(g.dest, ".git"), "main")) {
		t.Errorf("argv %q", c.Argv)
	}
	// the environment is the clone's complete private one (HOME and gitconfig of a directory of the Bridge's own, nothing inherited), and git does not start in the clone
	if len(c.Env) != 7 || !strings.HasPrefix(c.Env[0], "HOME="+g.h.cfg.RegistryDir+"/"+gitHomePrefix) || c.Env[2] != "GIT_CONFIG_NOSYSTEM=1" || c.Env[3] != "GIT_TERMINAL_PROMPT=0" {
		t.Errorf("env %q", c.Env)
	}
	if !strings.HasPrefix(c.Dir, g.h.cfg.RegistryDir+"/"+gitHomePrefix) {
		t.Errorf("git started in %s", c.Dir)
	}
	if _, serr := os.Stat(c.Dir); serr == nil {
		t.Error("the private git home was left behind")
	}
	b, rerr := os.ReadFile(filepath.Join(g.dest, RefreshedMarker))
	if rerr != nil || strings.TrimSpace(string(b)) != "1800000000" {
		t.Errorf("marker %q %v", b, rerr)
	}
	// the next failed refresh reports the age from the marker, not from the clone's creation
	g.now = g.now.Add(90 * time.Minute)
	g.r.now = func() time.Time { return g.now }
	g.run.fn = func(context.Context, RunSpec) (RunResult, error) { return RunResult{ExitCode: 128}, nil }
	age, err = g.r.Refresh(context.Background(), "shyntr", g.rem)
	wantRefreshReason(t, err, ReasonRefreshFailed)
	if age != 90*time.Minute {
		t.Errorf("age %v", age)
	}
}

func TestARefreshThatFailsLeavesTheClosedReasonAndTheAgeOfTheCloneAndTouchesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		fn     func(context.Context, RunSpec) (RunResult, error)
		reason string
	}{
		"git exits non-zero":        {func(context.Context, RunSpec) (RunResult, error) { return RunResult{ExitCode: 1}, nil }, ReasonRefreshFailed},
		"git is lost":               {func(context.Context, RunSpec) (RunResult, error) { return RunResult{}, errors.New("lost") }, ReasonRefreshFailed},
		"git cannot be started":     {func(context.Context, RunSpec) (RunResult, error) { return RunResult{}, ErrNotStarted }, ReasonRefreshGit},
		"git runs past the time":    {func(ctx context.Context, _ RunSpec) (RunResult, error) { <-ctx.Done(); return RunResult{}, ctx.Err() }, ReasonRefreshTimeout},
		"the fetch grows the clone": {nil, ReasonRefreshTooBig},
		"the fetch grows the clone and ends before the next look": {func(context.Context, RunSpec) (RunResult, error) { return RunResult{}, nil }, ReasonRefreshTooBig},
	} {
		g := newRefreshRig(t)
		g.h.cfg.CloneTimeout = 150 * time.Millisecond
		g.h.cfg.CloneMaxBytes = 1 << 20
		g.run.fn = c.fn
		if strings.Contains(name, "ends before") {
			g.r.poll = time.Hour // only the measure after the run can see it
			g.run.fn = func(context.Context, RunSpec) (RunResult, error) {
				_ = os.WriteFile(filepath.Join(g.dest, ".git", "big"), make([]byte, 2<<20), 0o644)
				return RunResult{}, nil
			}
		}
		if c.fn == nil {
			g.run.fn = func(ctx context.Context, _ RunSpec) (RunResult, error) {
				_ = os.WriteFile(filepath.Join(g.dest, ".git", "big"), make([]byte, 2<<20), 0o644)
				<-ctx.Done()
				return RunResult{}, ctx.Err()
			}
		}
		age, err := g.r.Refresh(context.Background(), "shyntr", g.rem)
		if err == nil || err.Reason != c.reason {
			t.Errorf("%s: %v, want %s", name, err, c.reason)
			continue
		}
		if age != 48*time.Hour {
			t.Errorf("%s: age %v, want the clone's own 48h", name, age)
		}
		if _, serr := os.Lstat(filepath.Join(g.dest, RefreshedMarker)); serr == nil {
			t.Errorf("%s: a failed refresh recorded a time", name)
		}
	}
}

// What the refresh refuses before it runs git: the checks of the clone, and a HEAD that is not a plain branch.
func TestARefreshRefusesAClonePastTheCloneChecksBeforeAnyGitRuns(t *testing.T) {
	type mut func(t *testing.T, g *refreshRig)
	put := func(rel, body string, mode os.FileMode) mut {
		return func(t *testing.T, g *refreshRig) {
			p := filepath.Join(g.dest, rel)
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, []byte(body), mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, c := range map[string]struct {
		m      mut
		reason string
	}{
		"an origin that is not the built URL": {put(".git/config", "[remote \"origin\"]\n\turl = https://github.com/evil/x.git\n", 0o644), ReasonRefreshSource},
		"an executable hook":                  {put(".git/hooks/post-merge", "#!/bin/sh\n", 0o755), ReasonRefreshSource},
		"alternates":                          {put(".git/objects/info/alternates", "/etc\n", 0o644), ReasonRefreshSource},
		"http alternates":                     {put(".git/objects/info/http-alternates", "http://x\n", 0o644), ReasonRefreshSource},
		"a shallow file":                      {put(".git/shallow", "abc\n", 0o644), ReasonRefreshSource},
		"grafts":                              {put(".git/info/grafts", "abc\n", 0o644), ReasonRefreshSource},
		"a commondir":                         {put(".git/commondir", "../x\n", 0o644), ReasonRefreshSource},
		"a detached HEAD":                     {put(".git/HEAD", "0123456789012345678901234567890123456789\n", 0o644), ReasonRefreshBranch},
		"a HEAD of another shape":             {put(".git/HEAD", "ref: refs/remotes/origin/main\n", 0o644), ReasonRefreshBranch},
		"a branch that is an option":          {put(".git/HEAD", "ref: refs/heads/--upload-pack=x\n", 0o644), ReasonRefreshBranch},
		"a branch that starts with a dash":    {put(".git/HEAD", "ref: refs/heads/-f\n", 0o644), ReasonRefreshBranch},
		"a branch with a revision operator":   {put(".git/HEAD", "ref: refs/heads/a..b\n", 0o644), ReasonRefreshBranch},
		"a branch with a space":               {put(".git/HEAD", "ref: refs/heads/a b\n", 0o644), ReasonRefreshBranch},
		"a clone past the size bound":         {put("big", strings.Repeat("x", 2<<20), 0o644), ReasonRefreshTooBig},
		"a .git that is a file": {func(t *testing.T, g *refreshRig) {
			if err := os.RemoveAll(filepath.Join(g.dest, ".git")); err != nil {
				t.Fatal(err)
			}
			put(".git", "gitdir: /elsewhere\n", 0o644)(t, g)
		}, ReasonRefreshSource},
		"a .git that is a link": {func(t *testing.T, g *refreshRig) {
			if err := os.Rename(filepath.Join(g.dest, ".git"), filepath.Join(g.h.cfg.CloneRoot, "elsewhere")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(g.h.cfg.CloneRoot, "elsewhere"), filepath.Join(g.dest, ".git")); err != nil {
				t.Fatal(err)
			}
		}, ReasonRefreshSource},
		"no clone at all": {func(t *testing.T, g *refreshRig) {
			if err := os.RemoveAll(g.dest); err != nil {
				t.Fatal(err)
			}
		}, ReasonRefreshSource},
	} {
		g := newRefreshRig(t)
		g.h.cfg.CloneMaxBytes = 1 << 20
		c.m(t, g)
		_, err := g.r.Refresh(context.Background(), "shyntr", g.rem)
		if err == nil || err.Reason != c.reason {
			t.Errorf("%s: %v, want %s", name, err, c.reason)
		}
		if len(g.run.calls) != 0 {
			t.Errorf("%s: git ran", name)
		}
	}
	// a name or a remote that is not valid, git that is not there
	g := newRefreshRig(t)
	if _, err := g.r.Refresh(context.Background(), "../x", g.rem); err == nil || len(g.run.calls) != 0 {
		t.Errorf("a bad name: %v", err)
	}
	if _, err := g.r.Refresh(context.Background(), "shyntr", Remote{Org: "a b", Repo: "c"}); err == nil || len(g.run.calls) != 0 {
		t.Errorf("a bad remote: %v", err)
	}
	if _, err := (*Refresher)(nil).Refresh(context.Background(), "shyntr", g.rem); err == nil {
		t.Error("an unwired refresher")
	}
}

// a second refresh of the same clone at the same time is refused, not run beside the first
func TestTwoRefreshesOfOneCloneNeverRunTogether(t *testing.T) {
	g := newRefreshRig(t)
	in, release := make(chan struct{}), make(chan struct{})
	g.run.fn = func(context.Context, RunSpec) (RunResult, error) { close(in); <-release; return RunResult{}, nil }
	done := make(chan *Error, 1)
	go func() { _, e := g.r.Refresh(context.Background(), "shyntr", g.rem); done <- e }()
	<-in
	_, err := g.r.Refresh(context.Background(), "shyntr", g.rem)
	if err == nil || err.Code != "CONFLICT" {
		t.Errorf("the second: %v", err)
	}
	close(release)
	if e := <-done; e != nil {
		t.Errorf("the first: %v", e)
	}
	g.run.fn = func(context.Context, RunSpec) (RunResult, error) { return RunResult{}, nil }
	if _, err := g.r.Refresh(context.Background(), "shyntr", g.rem); err != nil {
		t.Errorf("after: %v", err)
	}
}

// The real git binary through the whole refresh, offline (the https URL is rewritten to a local repository and the file protocol allowed; everything else is the production argv and
// environment): the clone's branch moves to the remote's new commit, the clone's working tree is not touched, and a clone of it made as the seed makes it holds the new file.
func TestARealGitRefreshMovesTheBranchAndNothingElse(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	genv := func() []string {
		return []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@invalid"}
	}
	run := func(dir string, args ...string) string {
		cmd := exec.Command(git, args...)
		cmd.Dir = dir
		cmd.Env = genv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	src := filepath.Join(t.TempDir(), "src")
	run("", "init", "-q", "-b", "main", src)
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(src, "add", "a.txt")
	run(src, "commit", "-q", "-m", "one")
	h := newHarness(t)
	h.cfg.CredentialHelper = ""
	rem := shyntr(t, "shyntr")
	off := offlineGit{real: &ExecRunner{Path: git}, from: rem.URL(), to: "file://" + src}
	cl := NewCloner(h.cfg, h.reg, off)
	if cerr := cl.Run(context.Background(), "shyntr", rem); cerr != nil {
		t.Fatalf("clone: %v", cerr)
	}
	dest := cl.Dest("shyntr")
	// the remote moves on: a new file and a changed one
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "b.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(src, "add", "-A")
	run(src, "commit", "-q", "-m", "two")
	newHead := run(src, "rev-parse", "HEAD")
	oldHead := run(dest, "rev-parse", "HEAD")
	if oldHead == newHead {
		t.Fatal("the fixture did not move")
	}
	cfgBefore, _ := os.ReadFile(filepath.Join(dest, ".git", "config"))

	r := NewRefresher(h.cfg, off)
	if age, rerr := r.Refresh(context.Background(), "shyntr", rem); rerr != nil || age != 0 {
		t.Fatalf("refresh: %v %v", age, rerr)
	}
	if got := run(dest, "rev-parse", "refs/heads/main"); got != newHead {
		t.Errorf("the branch is %s, want %s", got, newHead)
	}
	if got := run(dest, "rev-parse", "refs/remotes/origin/main"); got != newHead {
		t.Errorf("the remote-tracking ref is %s, want %s", got, newHead)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "a.txt")); string(b) != "one\n" {
		t.Errorf("the clone's working tree was touched: %q", b)
	}
	if _, serr := os.Lstat(filepath.Join(dest, "b.txt")); serr == nil {
		t.Error("the clone's working tree was touched: b.txt")
	}
	if cfgAfter, _ := os.ReadFile(filepath.Join(dest, ".git", "config")); string(cfgAfter) != string(cfgBefore) {
		t.Errorf("the clone's config changed:\n%s", cfgAfter)
	}
	if verr := VerifyClone(dest, rem); verr != nil {
		t.Errorf("the clone no longer passes its checks: %v", verr)
	}
	// a clone made the way the seed makes it has the present state
	seeded := filepath.Join(t.TempDir(), "work")
	run("", "-c", "protocol.file.allow=always", "clone", "-q", "--no-local", "--no-hardlinks", "--template=", "--no-tags", "--single-branch", "--", dest, seeded)
	if b, _ := os.ReadFile(filepath.Join(seeded, "a.txt")); string(b) != "two\n" {
		t.Errorf("the seeded copy has %q", b)
	}
	if _, serr := os.Lstat(filepath.Join(seeded, "b.txt")); serr != nil {
		t.Errorf("the seeded copy lacks b.txt: %v", serr)
	}
}
