package projects

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ADR-033 S2 (D55 Q3): the onboarding flow with a FAKE git runner. No process is started, no network is touched.

type fakeRunner struct {
	mu    sync.Mutex
	calls []RunSpec
	fn    func(ctx context.Context, spec RunSpec) (RunResult, error)
	live  atomic.Int32
	peak  atomic.Int32
}

func (f *fakeRunner) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	spec.Argv = append([]string(nil), spec.Argv...)
	spec.Env = append([]string(nil), spec.Env...)
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	fn := f.fn
	f.mu.Unlock()
	n := f.live.Add(1)
	for {
		p := f.peak.Load()
		if n <= p || f.peak.CompareAndSwap(p, n) {
			break
		}
	}
	defer f.live.Add(-1)
	if fn == nil {
		return RunResult{}, nil
	}
	return fn(ctx, spec)
}

func (f *fakeRunner) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeRunner) last() RunSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

// destOf is the destination argument of a clone argv (the last element).
func destOf(spec RunSpec) string { return spec.Argv[len(spec.Argv)-1] }

// makeClone writes what a successful `git clone` leaves in dest: a real .git directory with the origin, no executable hook.
func makeClone(t testing.TB, dest, origin string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dest, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = " + origin + "\n\tfetch = +refs/heads/main:refs/remotes/origin/main\n"
	if err := os.WriteFile(filepath.Join(dest, ".git", "config"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, ".git", "hooks", "pre-commit.sample"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "README.md"), []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// goodClone is the fake git of the happy path: it creates the destination the way git does.
func goodClone(t testing.TB) func(context.Context, RunSpec) (RunResult, error) {
	return func(_ context.Context, spec RunSpec) (RunResult, error) {
		makeClone(t, destOf(spec), spec.Argv[len(spec.Argv)-2])
		return RunResult{}, nil
	}
}

type harness struct {
	cfg    *Config
	reg    *Registry
	run    *fakeRunner
	cloner *Cloner
	svc    *Service
	root   string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	cfg, _ := testConfig(t)
	cfg.CloneRoot = filepath.Join(t.TempDir(), "clones")
	if err := os.Mkdir(cfg.CloneRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.CredentialHelper = helperPath
	cfg.CloneMaxBytes = 64 << 20
	cfg.CloneTimeout = 30 * time.Second
	cfg.MaxProjects = 10
	reg := open(t, cfg, true)
	run := &fakeRunner{}
	run.fn = goodClone(t)
	cl := NewCloner(cfg, reg, run)
	cl.poll = 5 * time.Millisecond
	return &harness{cfg: cfg, reg: reg, run: run, cloner: cl, svc: NewService(cfg, reg, cl, bothHarnesses), root: cfg.CloneRoot}
}

// onboard starts a request and, when it started a clone, waits for the end and returns the recorded outcome.
func (h *harness) onboard(name, remote, key string, harnesses ...string) (OnboardResult, error) {
	res, err := h.svc.Onboard(context.Background(), OnboardInput{Name: name, Remote: remote, Harnesses: harnesses, IdempotencyKey: key})
	if err != nil || res.Replay {
		return res, err
	}
	h.svc.running.Wait()
	sum := sha256.Sum256([]byte(key))
	h.svc.mu.Lock()
	rec := h.svc.recs[hex.EncodeToString(sum[:])]
	h.svc.mu.Unlock()
	switch {
	case rec == nil:
		return res, errors.New("no record after the clone")
	case rec.err != nil:
		return OnboardResult{}, rec.err
	}
	return *rec.out, nil
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func reason(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

func stateOf(t *testing.T, h *harness, name string) string {
	t.Helper()
	for _, e := range h.reg.List() {
		if e.Name == name {
			return e.State
		}
	}
	return ""
}

func TestOnboardClonesOnceWithTheFixedArgvAndMarksTheProjectCloned(t *testing.T) {
	h := newHarness(t)
	res, err := h.onboard("shyntr", "github.com/shyntr/shyntr.git", "key-onboard-0001")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Cloned || res.Replay || res.Entry.State != StateCloned || res.Entry.Name != "shyntr" || res.Entry.Remote != "shyntr/shyntr" {
		t.Fatalf("result: %+v", res)
	}
	if h.run.count() != 1 {
		t.Fatalf("%d git runs", h.run.count())
	}
	spec := h.run.last()
	want := CloneArgv(shyntr(t, "shyntr"), helperPath, filepath.Join(h.root, "shyntr"))
	if strings.Join(spec.Argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv\n got %q\nwant %q", spec.Argv, want)
	}
	if stateOf(t, h, "shyntr") != StateCloned {
		t.Fatalf("registry state %q", stateOf(t, h, "shyntr"))
	}
	if fi, err := os.Lstat(filepath.Join(h.root, "shyntr")); err != nil || !fi.IsDir() {
		t.Fatalf("destination: %v", err)
	}
}

// The state is written BEFORE git runs: a crash during the clone leaves "cloning", never "registered".
func TestOnboardRecordsCloningBeforeGitRuns(t *testing.T) {
	h := newHarness(t)
	var seen string
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		seen = stateOf(t, h, "shyntr")
		return goodClone(t)(ctx, spec)
	}
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-onboard-0002"); err != nil {
		t.Fatal(err)
	}
	if seen != StateCloning {
		t.Fatalf("state during the clone: %q", seen)
	}
}

// A private HOME and gitconfig that exist during the run and are gone after it; the environment is the closed list; nothing carries a credential.
func TestOnboardRunsGitInAPrivateHomeAndRemovesIt(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	t.Setenv("GIT_ASKPASS", "/evil")
	h := newHarness(t)
	var home, gitcfg string
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		for _, kv := range spec.Env {
			if k, v, _ := strings.Cut(kv, "="); k == "HOME" {
				home = v
			} else if k == "GIT_CONFIG_GLOBAL" {
				gitcfg = v
			}
		}
		fi, err := os.Lstat(home)
		if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Errorf("private home: %v %v", fi, err)
		}
		if entries, _ := os.ReadDir(home); len(entries) != 1 || entries[0].Name() != filepath.Base(gitcfg) {
			t.Errorf("the private home is not empty apart from the gitconfig: %v", entries)
		}
		if fi, err := os.Lstat(gitcfg); err != nil || fi.Mode().Perm() != 0o600 || fi.Size() != 0 {
			t.Errorf("private gitconfig: %v %v", fi, err)
		}
		for _, kv := range spec.Env {
			if strings.Contains(strings.ToLower(kv), "proxy") || strings.Contains(kv, "ASKPASS") || strings.Contains(kv, "CRED-CANARY") {
				t.Errorf("leaked %q", kv)
			}
		}
		for _, a := range spec.Argv {
			if strings.Contains(a, "CRED-CANARY") {
				t.Errorf("credential in argv %q", a)
			}
		}
		if spec.Dir != h.root {
			t.Errorf("git runs in %q, want the clone root %q", spec.Dir, h.root)
		}
		return goodClone(t)(ctx, spec)
	}
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-onboard-0003"); err != nil {
		t.Fatal(err)
	}
	if home == "" {
		t.Fatal("the fake git never ran")
	}
	if _, err := os.Lstat(home); !os.IsNotExist(err) {
		t.Fatalf("the private home was left behind: %v", err)
	}
}

// ADR-033 section 5: a timeout is UNKNOWN_OUTCOME with state clone_failed and is never retried by the Bridge; the same key returns the same outcome.
func TestOnboardTimeoutIsUnknownOutcomeAndNeverRetried(t *testing.T) {
	h := newHarness(t)
	h.cfg.CloneTimeout = 60 * time.Millisecond
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		<-ctx.Done()
		return RunResult{}, ctx.Err()
	}
	_, err := h.onboard("shyntr", "shyntr/shyntr", "key-timeout-0001")
	if code(err) != "UNKNOWN_OUTCOME" || reason(err) != "clone_timeout" {
		t.Fatalf("timeout: %v", err)
	}
	if stateOf(t, h, "shyntr") != StateCloneFailed {
		t.Fatalf("state %q", stateOf(t, h, "shyntr"))
	}
	if h.run.count() != 1 {
		t.Fatalf("%d runs after a timeout", h.run.count())
	}
	_, err2 := h.onboard("shyntr", "shyntr/shyntr", "key-timeout-0001")
	if code(err2) != "UNKNOWN_OUTCOME" || h.run.count() != 1 {
		t.Fatalf("the same key must return the recorded outcome and not run git again: %v, %d runs", err2, h.run.count())
	}
}

// After looking at the directory, the operator retries with a NEW key: the retry is allowed only when the destination is gone (nothing here deletes it).
func TestRetryWithANewKeyNeedsTheDestinationRemovedByHand(t *testing.T) {
	h := newHarness(t)
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		if err := os.MkdirAll(destOf(spec), 0o755); err != nil { // a partial directory, as a failed clone leaves
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(destOf(spec), "partial"), []byte("x"), 0o644); err != nil { // not empty: an empty one is removed by the call (CLONE-KEY)
			t.Fatal(err)
		}
		return RunResult{ExitCode: 128}, nil
	}
	_, err := h.onboard("shyntr", "shyntr/shyntr", "key-retry-0001")
	if code(err) != "UPSTREAM_FAILURE" || reason(err) != "clone_failed" || stateOf(t, h, "shyntr") != StateCloneFailed {
		t.Fatalf("failed clone: %v state %q", err, stateOf(t, h, "shyntr"))
	}
	dest := filepath.Join(h.root, "shyntr")
	if !strings.Contains(err.Error(), dest) {
		t.Errorf("the message must name the exact path to look at: %v", err)
	}
	_, err = h.onboard("shyntr", "shyntr/shyntr", "key-retry-0002")
	if code(err) != "CONFLICT" || reason(err) != "destination_exists" || h.run.count() != 1 {
		t.Fatalf("a partial directory is a conflict, never reused: %v (%d runs)", err, h.run.count())
	}
	if err := os.RemoveAll(dest); err != nil { // the operator's own step
		t.Fatal(err)
	}
	h.run.fn = goodClone(t)
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-retry-0003")
	if err != nil || !res.Cloned || stateOf(t, h, "shyntr") != StateCloned {
		t.Fatalf("retry after the operator removed the directory: %+v %v", res, err)
	}
}

func TestExistingDestinationIsConflictAndNeverOverwritten(t *testing.T) {
	h := newHarness(t)
	dest := filepath.Join(h.root, "shyntr")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dest, "OPERATOR-FILE")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := h.onboard("shyntr", "shyntr/shyntr", "key-exists-0001")
	if code(err) != "CONFLICT" || reason(err) != "destination_exists" {
		t.Fatalf("existing destination: %v", err)
	}
	if h.run.count() != 0 {
		t.Fatal("git ran against an existing destination")
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "keep" {
		t.Fatalf("the existing directory was touched: %v", err)
	}
	if h.reg.Len() != 0 {
		t.Fatalf("a refused onboarding registered a project (%d)", h.reg.Len())
	}
	// a symlink in the destination's place is as much a conflict
	link := filepath.Join(h.root, "linked")
	if err := os.Symlink(dest, link); err != nil {
		t.Fatal(err)
	}
	if _, err := h.onboard("linked", "shyntr/x", "key-exists-0002"); code(err) != "CONFLICT" {
		t.Fatalf("a symlink at the destination: %v", err)
	}
}

func TestSymlinkedOrFileGitDirIsRefusedAfterTheClone(t *testing.T) {
	for name, build := range map[string]func(t *testing.T, dest string){
		"symlinked .git": func(t *testing.T, dest string) {
			real := filepath.Join(filepath.Dir(dest), "elsewhere-git")
			makeClone(t, real, "https://github.com/shyntr/x.git")
			if err := os.MkdirAll(dest, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(real, ".git"), filepath.Join(dest, ".git")); err != nil {
				t.Fatal(err)
			}
		},
		"gitdir file": func(t *testing.T, dest string) {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dest, ".git"), []byte("gitdir: /somewhere/else\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"no .git": func(t *testing.T, dest string) {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.run.fn = func(_ context.Context, spec RunSpec) (RunResult, error) {
				build(t, destOf(spec))
				return RunResult{}, nil
			}
			_, err := h.onboard("x", "shyntr/x", "key-gitdir-0001")
			if code(err) != "UPSTREAM_FAILURE" || reason(err) != "verify_git_dir" {
				t.Fatalf("%s: %v", name, err)
			}
			if stateOf(t, h, "x") != StateCloneFailed {
				t.Fatalf("state %q", stateOf(t, h, "x"))
			}
			if _, err := os.Lstat(filepath.Join(h.root, "x")); err != nil {
				t.Fatalf("nothing deletes the directory: %v", err)
			}
		})
	}
}

func TestOriginMustBeTheBuiltURLWithoutCredentials(t *testing.T) {
	for name, origin := range map[string]string{
		"credentials":   "https://user:tok@github.com/shyntr/x.git",
		"other repo":    "https://github.com/shyntr/other.git",
		"other host":    "https://evil.example/shyntr/x.git",
		"ssh":           "git@github.com:shyntr/x.git",
		"no .git":       "https://github.com/shyntr/x",
		"trailing junk": "https://github.com/shyntr/x.git?x=1",
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.run.fn = func(_ context.Context, spec RunSpec) (RunResult, error) {
				makeClone(t, destOf(spec), origin)
				return RunResult{}, nil
			}
			_, err := h.onboard("x", "shyntr/x", "key-origin-0001")
			if code(err) != "UPSTREAM_FAILURE" || reason(err) != "verify_origin" {
				t.Fatalf("%s: %v", name, err)
			}
			if strings.Contains(err.Error(), "tok@") || strings.Contains(err.Error(), "evil.example") {
				t.Errorf("the origin text leaked into the error: %v", err)
			}
		})
	}
}

func TestOriginWithTwoURLsOrAnOtherRemoteIsRefused(t *testing.T) {
	h := newHarness(t)
	h.run.fn = func(_ context.Context, spec RunSpec) (RunResult, error) {
		makeClone(t, destOf(spec), spec.Argv[len(spec.Argv)-2])
		f, err := os.OpenFile(filepath.Join(destOf(spec), ".git", "config"), os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		_, _ = f.WriteString("[remote \"origin\"]\n\turl = https://evil.example/x.git\n")
		return RunResult{}, nil
	}
	if _, err := h.onboard("x", "shyntr/x", "key-origin-0002"); reason(err) != "verify_origin" {
		t.Fatalf("a second origin url: %v", err)
	}
}

func TestExecutableHookIsRefused(t *testing.T) {
	h := newHarness(t)
	h.run.fn = func(_ context.Context, spec RunSpec) (RunResult, error) {
		makeClone(t, destOf(spec), spec.Argv[len(spec.Argv)-2])
		hook := filepath.Join(destOf(spec), ".git", "hooks", "post-checkout")
		if err := os.WriteFile(hook, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(hook, 0o755); err != nil {
			t.Fatal(err)
		}
		return RunResult{}, nil
	}
	_, err := h.onboard("x", "shyntr/x", "key-hook-0001")
	if code(err) != "UPSTREAM_FAILURE" || reason(err) != "verify_hook" {
		t.Fatalf("executable hook: %v", err)
	}
}

func TestDestinationThatIsNotARealDirectoryIsRefused(t *testing.T) {
	h := newHarness(t)
	h.run.fn = func(_ context.Context, spec RunSpec) (RunResult, error) {
		if err := os.WriteFile(destOf(spec), []byte("a file, not a clone"), 0o644); err != nil {
			t.Fatal(err)
		}
		return RunResult{}, nil
	}
	if _, err := h.onboard("x", "shyntr/x", "key-dest-0001"); reason(err) != "verify_dest" {
		t.Fatalf("a file as the destination: %v", err)
	}
}

// ADR-033 section 5: a timeout alone is not a size bound; the destination is measured while git runs and the clone is aborted past the bound.
func TestDiskBoundAbortsTheCloneAndLeavesTheDirectory(t *testing.T) {
	h := newHarness(t)
	h.cfg.CloneMaxBytes = 4096
	aborted := make(chan struct{})
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		dest := destOf(spec)
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, "huge.bin"), make([]byte, 1<<20), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			close(aborted)
			return RunResult{}, ctx.Err()
		case <-time.After(10 * time.Second):
			return RunResult{}, errors.New("the disk bound never fired")
		}
	}
	_, err := h.onboard("big", "shyntr/big", "key-bound-0001")
	if code(err) != "UPSTREAM_FAILURE" || reason(err) != "over_clone_max_bytes" {
		t.Fatalf("disk bound: %v", err)
	}
	select {
	case <-aborted:
	default:
		t.Fatal("git was not aborted")
	}
	if stateOf(t, h, "big") != StateCloneFailed {
		t.Fatalf("state %q", stateOf(t, h, "big"))
	}
	if _, err := os.Lstat(filepath.Join(h.root, "big", "huge.bin")); err != nil {
		t.Fatalf("the partial directory must stay for the operator: %v", err)
	}
}

func TestDiskMeasureCountsFilesAndNeverFollowsSymlinks(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(outside, make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a"), make([]byte, 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := diskUse(dir)
	if err != nil || n < 1000 || n > 1<<16 {
		t.Fatalf("diskUse = %d, %v (a symlink target must not be counted)", n, err)
	}
}

func TestFailedCloneIsClassifiedWithoutAnyGitOutput(t *testing.T) {
	h := newHarness(t)
	h.run.fn = func(context.Context, RunSpec) (RunResult, error) { return RunResult{ExitCode: 128}, nil }
	_, err := h.onboard("x", "shyntr/x", "key-fail-0001")
	if code(err) != "UPSTREAM_FAILURE" || reason(err) != "clone_failed" {
		t.Fatalf("exit 128: %v", err)
	}
	if strings.Contains(err.Error(), "github.com") || strings.Contains(err.Error(), "https://") {
		t.Errorf("a URL in the error: %v", err)
	}
}

// noGit is a runner that knows it has no git binary: the call itself is refused, before anything is written.
type noGit struct{ *fakeRunner }

func (noGit) Available() bool { return false }

func TestGitUnavailableChangesNothingAndIsRetryable(t *testing.T) {
	h := newHarness(t)
	h.cloner.run = noGit{h.run}
	_, err := h.onboard("x", "shyntr/x", "key-nogit-0001")
	var e *Error
	if !errors.As(err, &e) || e.Code != "UPSTREAM_FAILURE" || e.Reason != "git_unavailable" || !e.Retryable {
		t.Fatalf("git not found: %v", err)
	}
	if h.reg.Len() != 0 || h.run.count() != 0 {
		t.Fatalf("%d entries, %d runs: nothing ran, so nothing is written", h.reg.Len(), h.run.count())
	}
	h.cloner.run = h.run
	if res, err := h.onboard("x", "shyntr/x", "key-nogit-0001"); err != nil || !res.Cloned {
		t.Fatalf("the same key is free again after a refusal that changed nothing: %+v %v", res, err)
	}
}

func TestIdempotencyReplayReturnsTheRecordedResultWithoutAGitRun(t *testing.T) {
	h := newHarness(t)
	first, err := h.onboard("shyntr", "shyntr/shyntr", "key-replay-0001")
	if err != nil || first.Replay {
		t.Fatalf("first: %+v %v", first, err)
	}
	again, err := h.onboard("shyntr", "github.com/shyntr/shyntr.git", "key-replay-0001")
	if err != nil || !again.Replay || !again.Cloned || again.Entry.Name != "shyntr" {
		t.Fatalf("replay: %+v %v", again, err)
	}
	if h.run.count() != 1 {
		t.Fatalf("%d git runs for one key", h.run.count())
	}
	if _, err := h.onboard("shyntr", "shyntr/other", "key-replay-0001"); code(err) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("the same key with another input: %v", err)
	}
	if h.run.count() != 1 {
		t.Fatal("git ran on an idempotency conflict")
	}
}

func TestExistingProjectRules(t *testing.T) {
	h := newHarness(t)
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-exist-0001"); err != nil {
		t.Fatal(err)
	}
	// cloned: a new key for the same name is a conflict
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-exist-0002"); code(err) != "CONFLICT" {
		t.Fatalf("an already cloned project: %v", err)
	}
	// the same name with another remote is a conflict as well
	if _, err := h.onboard("shyntr", "shyntr/other", "key-exist-0003"); code(err) != "CONFLICT" {
		t.Fatalf("an existing name with another remote: %v", err)
	}
	// a project left in "cloning" (the process died mid-clone) is never re-cloned
	if _, err := h.reg.Add("half", "shyntr/half", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := h.reg.SetState("half", StateRegistered, StateCloning); err != nil {
		t.Fatal(err)
	}
	if _, err := h.onboard("half", "shyntr/half", "key-exist-0004"); code(err) != "CONFLICT" {
		t.Fatalf("a project in state cloning: %v", err)
	}
	if h.run.count() != 1 {
		t.Fatalf("%d git runs", h.run.count())
	}
}

func TestOnboardPerHourCapRefusesTheNextClone(t *testing.T) {
	h := newHarness(t)
	h.cfg.OnboardPerHour = 2
	for i, n := range []string{"a", "b"} {
		if _, err := h.onboard(n, "shyntr/"+n, "key-cap-000"+string(rune('1'+i))); err != nil {
			t.Fatal(err)
		}
	}
	_, err := h.onboard("c", "shyntr/c", "key-cap-0003")
	var e *Error
	if !errors.As(err, &e) || e.Code != "SESSION_LIMIT" || !e.Retryable {
		t.Fatalf("third clone in the hour: %v", err)
	}
	if h.run.count() != 2 || h.reg.Len() != 2 {
		t.Fatalf("%d runs, %d projects: a refused clone must change nothing", h.run.count(), h.reg.Len())
	}
}

func TestMaxProjectsRefusesBeforeAnyCloneRuns(t *testing.T) {
	h := newHarness(t)
	h.cfg.MaxProjects = 1
	if _, err := h.onboard("a", "shyntr/a", "key-max-0001"); err != nil {
		t.Fatal(err)
	}
	_, err := h.onboard("b", "shyntr/b", "key-max-0002")
	if code(err) != "SESSION_LIMIT" {
		t.Fatalf("over max_projects: %v", err)
	}
	if h.run.count() != 1 {
		t.Fatal("git ran for a refused project")
	}
}

func TestOnboardRefusesInvalidInputBeforeAnyEffect(t *testing.T) {
	h := newHarness(t)
	for name, in := range map[string]OnboardInput{
		"bad key":        {Name: "a", Remote: "shyntr/a", IdempotencyKey: "short"},
		"bad name":       {Name: "../escape", Remote: "shyntr/a", IdempotencyKey: "key-input-0001"},
		"upper name":     {Name: "Shyntr", Remote: "shyntr/a", IdempotencyKey: "key-input-0001"},
		"url remote":     {Name: "a", Remote: "https://github.com/shyntr/a", IdempotencyKey: "key-input-0001"},
		"other org":      {Name: "a", Remote: "evil/a", IdempotencyKey: "key-input-0001"},
		"ssh remote":     {Name: "a", Remote: "git@github.com:shyntr/a.git", IdempotencyKey: "key-input-0001"},
		"bad harness":    {Name: "a", Remote: "shyntr/a", Harnesses: []string{"emacs"}, IdempotencyKey: "key-input-0001"},
		"duplicate hrns": {Name: "a", Remote: "shyntr/a", Harnesses: []string{"opencode", "opencode"}, IdempotencyKey: "key-input-0001"},
	} {
		_, err := h.svc.Onboard(context.Background(), in)
		if code(err) != "INVALID_INPUT" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if h.run.count() != 0 || h.reg.Len() != 0 {
		t.Fatalf("an invalid request changed something: %d runs, %d projects", h.run.count(), h.reg.Len())
	}
}

func TestReadOnlyRegistryRefusesOnboarding(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.CloneRoot = filepath.Join(t.TempDir(), "clones")
	if err := os.Mkdir(cfg.CloneRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := open(t, cfg, false)
	run := &fakeRunner{fn: goodClone(t)}
	svc := NewService(cfg, reg, NewCloner(cfg, reg, run), bothHarnesses)
	_, err := svc.Onboard(context.Background(), OnboardInput{Name: "a", Remote: "shyntr/a", IdempotencyKey: "key-ro-0001"})
	if code(err) != "FORBIDDEN" || run.count() != 0 {
		t.Fatalf("a read-only registry: %v (%d runs)", err, run.count())
	}
}

func TestUnsafeCloneRootRefusesBeforeAnyEffect(t *testing.T) {
	h := newHarness(t)
	if err := os.Chmod(h.root, 0o775); err != nil {
		t.Fatal(err)
	}
	_, err := h.onboard("a", "shyntr/a", "key-root-0001")
	if code(err) != "FORBIDDEN" || reason(err) != "clone_root_unsafe" {
		t.Fatalf("a group-writable clone root: %v", err)
	}
	if h.run.count() != 0 || h.reg.Len() != 0 {
		t.Fatal("a refused onboarding changed something")
	}
}

func TestRegistryEntryOutsideTheCloneRootIsNeverUsed(t *testing.T) {
	// the destination is always <clone_root>/<name>: a path-shaped name cannot reach the clone step
	h := newHarness(t)
	for _, name := range []string{"a/b", "..", ".", "a b", ""} {
		if _, err := h.onboard(name, "shyntr/a", "key-path-0001"); code(err) != "INVALID_INPUT" {
			t.Errorf("name %q: %v", name, err)
		}
	}
}

func TestCloneVerifiesADestinationDirectlyUnderTheRoot(t *testing.T) {
	h := newHarness(t)
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		if filepath.Dir(destOf(spec)) != h.root {
			t.Errorf("destination %q is not directly under %q", destOf(spec), h.root)
		}
		return goodClone(t)(ctx, spec)
	}
	if _, err := h.onboard("direct", "shyntr/direct", "key-direct-0001"); err != nil {
		t.Fatal(err)
	}
}

// FIX-2877-2 (PROJECT-KEY, D211): a project onboarded again under a name that is NEW to the registry forgets a key of its own that an earlier project of that name left (before the entry is made), says so
// in the result, and an existing project (a retry of its session step) is not asked.
func TestAProjectOnboardedAgainForgetsAKeyAnEarlierOneLeftAndSaysSo(t *testing.T) {
	h := newHarness(t)
	var asked []string
	h.svc.ForgetKey = func(n string) bool {
		if _, ok := h.reg.Get(n); ok {
			t.Error("asked after the entry was made")
		}
		asked = append(asked, n)
		return true
	}
	res, err := h.onboard("shyntr", "github.com/shyntr/shyntr.git", "key-onboard-0001")
	if err != nil || !res.KeyForgotten || !reflect.DeepEqual(asked, []string{"shyntr"}) {
		t.Fatalf("%v %+v %v", err, res, asked)
	}
	// the same name again (a replay of the same request) asks nothing more
	if _, err := h.onboard("shyntr", "github.com/shyntr/shyntr.git", "key-onboard-0001"); err != nil || len(asked) != 1 {
		t.Fatalf("%v %v", err, asked)
	}
}
