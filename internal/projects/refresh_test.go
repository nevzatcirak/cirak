package projects

import (
	"context"
	"errors"
	"math/rand"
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

// FIX-1926 P2-1 (reviews #1933 D and #1934 A): git is stopped with SIGKILL and cannot remove what it was writing: a partial pack stays in the clone, and counted against
// projects.clone_max_bytes it made every later refresh (`refresh_too_large`) and the seed (`seed_too_large`) refuse the project.
func leaveResidue(t *testing.T, dest string, size int) {
	t.Helper()
	pack := filepath.Join(dest, ".git", "objects", "pack")
	inc := filepath.Join(dest, ".git", "objects", "incoming-x1y2z3")
	for _, d := range []string{pack, inc} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(pack, "tmp_pack_AbC123"), filepath.Join(pack, "tmp_idx_DeF456"), filepath.Join(inc, "obj")} {
		if err := os.WriteFile(f, make([]byte, size), 0o444); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAFetchThatEndedBadlyLeavesNoPartialPackAndTheDiskMeasureIsTheFirstOne(t *testing.T) {
	for name, c := range map[string]struct {
		fn     func(g *refreshRig) func(context.Context, RunSpec) (RunResult, error)
		reason string
	}{
		"stopped at the time bound": {func(g *refreshRig) func(context.Context, RunSpec) (RunResult, error) {
			return func(ctx context.Context, _ RunSpec) (RunResult, error) {
				leaveResidue(t, g.dest, 1<<10)
				<-ctx.Done()
				return RunResult{}, ctx.Err()
			}
		}, ReasonRefreshTimeout},
		"stopped at the size bound": {func(g *refreshRig) func(context.Context, RunSpec) (RunResult, error) {
			return func(ctx context.Context, _ RunSpec) (RunResult, error) {
				leaveResidue(t, g.dest, 1<<20)
				<-ctx.Done()
				return RunResult{}, ctx.Err()
			}
		}, ReasonRefreshTooBig},
		"git exits non-zero": {func(g *refreshRig) func(context.Context, RunSpec) (RunResult, error) {
			return func(context.Context, RunSpec) (RunResult, error) {
				leaveResidue(t, g.dest, 1<<10)
				return RunResult{ExitCode: 128}, nil
			}
		}, ReasonRefreshFailed},
		"the request is cancelled": {func(g *refreshRig) func(context.Context, RunSpec) (RunResult, error) {
			return func(ctx context.Context, _ RunSpec) (RunResult, error) {
				leaveResidue(t, g.dest, 1<<10)
				<-ctx.Done()
				return RunResult{}, ctx.Err()
			}
		}, ReasonRefreshFailed},
	} {
		g := newRefreshRig(t)
		g.h.cfg.CloneTimeout = 150 * time.Millisecond
		g.h.cfg.CloneMaxBytes = 1 << 20
		// a finished pack of an earlier fetch is the clone's own and stays
		keep := filepath.Join(g.dest, ".git", "objects", "pack", "pack-0123.pack")
		if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keep, make([]byte, 4<<10), 0o444); err != nil {
			t.Fatal(err)
		}
		before, _ := diskUse(g.dest)
		g.run.fn = c.fn(g)
		ctx := context.Background()
		if name == "the request is cancelled" {
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			g.h.cfg.CloneTimeout = time.Minute
			go func() { time.Sleep(60 * time.Millisecond); cancel() }()
		}
		if _, err := g.r.Refresh(ctx, "shyntr", g.rem); err == nil || err.Reason != c.reason {
			t.Errorf("%s: %v, want %s", name, err, c.reason)
			continue
		}
		if after, _ := diskUse(g.dest); after != before {
			t.Errorf("%s: the clone measures %d after the failed fetch, %d before", name, after, before)
		}
		if _, err := os.Lstat(keep); err != nil {
			t.Errorf("%s: a finished pack was removed: %v", name, err)
		}
		// the next refresh is not refused for what the last one left
		g.run.fn = func(context.Context, RunSpec) (RunResult, error) { return RunResult{}, nil }
		g.h.cfg.CloneTimeout = time.Minute
		if _, err := g.r.Refresh(context.Background(), "shyntr", g.rem); err != nil {
			t.Errorf("%s: the next refresh: %v", name, err)
		}
	}
}

// A clone that an earlier run (or an earlier release) left with a partial pack is cleaned before it is measured, so it is neither refused nor counted.
func TestAPartialPackFromAnEarlierRunIsRemovedBeforeTheClonesSizeIsLookedAt(t *testing.T) {
	g := newRefreshRig(t)
	g.h.cfg.CloneMaxBytes = 1 << 20
	leaveResidue(t, g.dest, 2<<20) // past the bound by itself
	if _, err := g.r.Refresh(context.Background(), "shyntr", g.rem); err != nil {
		t.Fatalf("a clone whose only excess is a partial pack: %v", err)
	}
	if n, _ := diskUse(g.dest); n > g.h.cfg.CloneMaxBytes {
		t.Errorf("the clone still measures %d", n)
	}
	// only those names: a file of the same directory with another name is not touched, and a link is not followed
	pack := filepath.Join(g.dest, ".git", "objects", "pack")
	other := filepath.Join(pack, "tmp_notes.txt")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(pack, "tmp_pack_link")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.r.Refresh(context.Background(), "shyntr", g.rem); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a file that is not a git temporary name was removed: %v", err)
	}
	if b, err := os.ReadFile(outside); err != nil || string(b) != "keep" {
		t.Errorf("a link was followed: %q %v", b, err)
	}
	if fi, err := os.Lstat(filepath.Join(pack, "tmp_pack_link")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("a link with a temporary name was removed or replaced: %v", err)
	}
}

// P3-1 of review #1933: the check of the clone AFTER the fetch is the only proof that the fetch wrote no hook and no second remote.
func TestWhatTheFetchLeftIsCheckedAsTheCloneIsChecked(t *testing.T) {
	for name, leave := range map[string]func(dest string){
		"an executable hook": func(dest string) {
			_ = os.MkdirAll(filepath.Join(dest, ".git", "hooks"), 0o755)
			_ = os.WriteFile(filepath.Join(dest, ".git", "hooks", "post-merge"), []byte("#!/bin/sh\n"), 0o755)
		},
		"another URL for the origin": func(dest string) {
			_ = os.WriteFile(filepath.Join(dest, ".git", "config"), []byte("[remote \"origin\"]\n\turl = https://example.com/x/y.git\n"), 0o644)
		},
	} {
		g := newRefreshRig(t)
		g.run.fn = func(context.Context, RunSpec) (RunResult, error) { leave(g.dest); return RunResult{}, nil }
		_, err := g.r.Refresh(context.Background(), "shyntr", g.rem)
		if err == nil || err.Reason != ReasonRefreshSource {
			t.Errorf("%s: %v, want %s", name, err, ReasonRefreshSource)
		}
		if _, serr := os.Lstat(filepath.Join(g.dest, RefreshedMarker)); serr == nil {
			t.Errorf("%s: a refresh that failed the check recorded a time", name)
		}
	}
}

// The names cleanPartial removes are the ones real git leaves: a real `git index-pack --stdin` fed half a pack and killed with SIGKILL (the way ExecRunner stops git), in a real clone.
func TestRealGitLeavesTheTemporaryNamesTheCleanupRemoves(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	env := []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@invalid"}
	g := func(dir string, in []byte, args ...string) []byte {
		cmd := exec.Command(git, args...)
		cmd.Dir, cmd.Env = dir, env
		if in != nil {
			cmd.Stdin = strings.NewReader(string(in))
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	src := filepath.Join(t.TempDir(), "src")
	g("", nil, "init", "-q", "-b", "main", src)
	blob := make([]byte, 1<<20)
	rnd := rand.New(rand.NewSource(7)) // incompressible: the pack is as large as the file
	_, _ = rnd.Read(blob)
	if err := os.WriteFile(filepath.Join(src, "big.bin"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	g(src, nil, "add", "big.bin")
	g(src, nil, "commit", "-q", "-m", "one")
	pack := g(src, []byte("HEAD\n"), "pack-objects", "--revs", "--stdout")
	g_ := newRefreshRig(t)
	gitDir := filepath.Join(g_.dest, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "objects", "pack"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(gitDir, "refs"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(git, "--git-dir="+gitDir, "index-pack", "--stdin")
	cmd.Env = env
	w, _ := cmd.StdinPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(pack[:len(pack)/2])
	var left string
	for i := 0; i < 200 && left == ""; i++ {
		es, _ := os.ReadDir(filepath.Join(gitDir, "objects", "pack"))
		for _, e := range es {
			if strings.HasPrefix(e.Name(), "tmp_pack_") {
				left = e.Name()
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if left == "" {
		t.Skip("this git keeps no tmp_pack_ file while it reads a pack")
	}
	if _, err := g_.r.Refresh(context.Background(), "shyntr", g_.rem); err != nil {
		t.Fatalf("a clone that real git left with a partial pack: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "objects", "pack", left)); err == nil {
		t.Errorf("%s of real git stayed", left)
	}
}

// FIX-1926 (review #1934 P3-2): a refresh has a time bound of its own, 60 s at most, whatever projects.clone_timeout_s says.
func TestARefreshIsBoundedBySixtySecondsWhateverTheCloneTimeoutSays(t *testing.T) {
	for name, c := range map[string]struct {
		cfg  time.Duration
		want time.Duration
	}{"the default clone timeout": {10 * time.Minute, MaxRefreshTime}, "a shorter one": {20 * time.Second, 20 * time.Second}} {
		g := newRefreshRig(t)
		g.h.cfg.CloneTimeout = c.cfg
		var left time.Duration
		g.run.fn = func(ctx context.Context, _ RunSpec) (RunResult, error) {
			dl, ok := ctx.Deadline()
			if ok {
				left = time.Until(dl)
			}
			return RunResult{}, nil
		}
		if _, err := g.r.Refresh(context.Background(), "shyntr", g.rem); err != nil {
			t.Fatal(err)
		}
		if left <= 0 || left > c.want || left < c.want-5*time.Second {
			t.Errorf("%s: the fetch had %v, want about %v", name, left, c.want)
		}
	}
}
