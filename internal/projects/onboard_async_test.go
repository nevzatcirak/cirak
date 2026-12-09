package projects

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// R970-FIX-1 (#972 B2): the call returns once the project is recorded as cloning; it never waits for git.
func TestOnboardReturnsWhileTheCloneIsStillRunning(t *testing.T) {
	h := newHarness(t)
	release := make(chan struct{})
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		<-release
		return goodClone(t)(ctx, spec)
	}
	got := make(chan OnboardResult, 1)
	go func() {
		res, _ := h.svc.Onboard(context.Background(), OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-async-0001"})
		got <- res
	}()
	select {
	case res := <-got:
		if res.Cloned || res.Entry.State != StateCloning {
			t.Errorf("result while git runs: %+v", res)
		}
		close(release)
	case <-time.After(2 * time.Second):
		close(release)
		<-got
		t.Fatal("onboard_repository waited for the clone")
	}
	for deadline := time.Now().Add(5 * time.Second); stateOf(t, h, "shyntr") != StateCloned; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("final state %q", stateOf(t, h, "shyntr"))
		}
	}
}

// R970-FIX-1 (#973 C2): the hourly cap holds under concurrency.
func TestOnboardPerHourCapHoldsForParallelRequests(t *testing.T) {
	h := newHarness(t)
	h.cfg.OnboardPerHour = 1
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		time.Sleep(50 * time.Millisecond)
		return goodClone(t)(ctx, spec)
	}
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = h.onboard(fmt.Sprintf("p%d", i), "shyntr/shyntr", fmt.Sprintf("key-parallel-%04d", i))
		}()
	}
	wg.Wait()
	time.Sleep(500 * time.Millisecond)
	if n := h.run.count(); n != 1 {
		t.Fatalf("%d clones with onboard_per_hour=1", n)
	}
}

// R970-FIX-1 (#973 C4): PATH is fixed, never the Bridge's own.
func TestCloneEnvPathIsFixed(t *testing.T) {
	t.Setenv("PATH", "/tmp/evil:/usr/bin")
	if env := CloneEnv("/h", "/h/gitconfig"); !slices.Contains(env, "PATH=/usr/bin:/bin") {
		t.Fatalf("env: %q", env)
	}
}

// One clone at a time: a second request is refused at once (never queued behind git), costs nothing of the hourly cap and keeps its key free.
func TestASecondCloneIsRefusedWhileOneRuns(t *testing.T) {
	h := newHarness(t)
	h.cfg.OnboardPerHour = 2
	release := make(chan struct{})
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		<-release
		return goodClone(t)(ctx, spec)
	}
	defer func() {
		if p := h.run.peak.Load(); p != 1 {
			t.Errorf("%d clones ran at once", p)
		}
	}()
	in := OnboardInput{Name: "one", Remote: "shyntr/shyntr", IdempotencyKey: "key-busy-0001"}
	if _, err := h.svc.Onboard(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if res, err := h.svc.Onboard(context.Background(), in); err != nil || !res.Replay || res.Cloned || res.Entry.State != StateCloning {
		t.Fatalf("same key while running: %+v %v", res, err)
	}
	second := OnboardInput{Name: "two", Remote: "shyntr/shyntr", IdempotencyKey: "key-busy-0002"}
	if _, err := h.svc.Onboard(context.Background(), second); reason(err) != "clone_in_progress" {
		t.Fatalf("second clone: %v", err)
	}
	close(release)
	h.svc.running.Wait()
	if _, err := h.onboard(second.Name, second.Remote, second.IdempotencyKey); err != nil {
		t.Fatalf("the refused key and the cap were not free: %v", err)
	}
}

// A cancelled request does not abort the clone; Close does, and records what happened.
func TestRequestEndKeepsTheCloneAndCloseStopsIt(t *testing.T) {
	h := newHarness(t)
	var runCtx context.Context
	started := make(chan struct{})
	h.run.fn = func(ctx context.Context, _ RunSpec) (RunResult, error) {
		runCtx = ctx
		close(started)
		<-ctx.Done()
		return RunResult{}, ctx.Err()
	}
	var ended []Finished
	h.svc.OnFinish(func(f Finished) { ended = append(ended, f) })
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := h.svc.Onboard(ctx, OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-close-0001"}); err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	time.Sleep(50 * time.Millisecond)
	if runCtx.Err() != nil {
		t.Fatal("the end of the request aborted the clone")
	}
	done := make(chan struct{})
	go func() { h.svc.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not stop the clone")
	}
	if stateOf(t, h, "shyntr") != StateCloneFailed || len(ended) != 1 || ended[0].Err == nil || ended[0].Err.Reason != "clone_lost" {
		t.Fatalf("state %q, outcome %+v", stateOf(t, h, "shyntr"), ended)
	}
	if _, err := h.svc.Onboard(context.Background(), OnboardInput{Name: "other", Remote: "shyntr/shyntr", IdempotencyKey: "key-close-0002"}); reason(err) != "shutting_down" {
		t.Fatalf("after Close: %v", err)
	}
}

// A git that cannot be started after the call returned gives back the state and the hourly count, and frees the key.
func TestLateGitUnavailableRollsBack(t *testing.T) {
	h := newHarness(t)
	h.cfg.OnboardPerHour = 1
	h.run.fn = func(context.Context, RunSpec) (RunResult, error) { return RunResult{}, ErrNotStarted }
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-late-0001"); err == nil {
		t.Fatal("the helper found a record for an abandoned key")
	}
	if got := stateOf(t, h, "shyntr"); got != StateRegistered {
		t.Fatalf("state %q", got)
	}
	h.run.fn = goodClone(t)
	if res, err := h.onboard("shyntr", "shyntr/shyntr", "key-late-0001"); err != nil || !res.Cloned {
		t.Fatalf("the same key after the rollback: %+v %v", res, err)
	}
}

// R970-FIX-1 (#973 C6): only Cirak's own leftover directories go at start; a file, a link and anything else stay.
func TestRemoveStaleHomesRemovesOnlyLeftoverGitHomes(t *testing.T) {
	h := newHarness(t)
	outside := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	at := func(n string) string { return filepath.Join(h.cfg.RegistryDir, n) }
	must(os.MkdirAll(at("git-home-123/sub"), 0o700))
	must(os.WriteFile(filepath.Join(outside, "keep"), nil, 0o600))
	must(os.Symlink(outside, at("git-home-123/link")))
	must(os.Symlink(outside, at("git-home-link")))
	must(os.WriteFile(at("git-home-file"), nil, 0o600))
	must(os.Mkdir(at("other"), 0o700))
	must(h.cloner.RemoveStaleHomes())
	if _, err := os.Lstat(at("git-home-123")); !os.IsNotExist(err) {
		t.Errorf("the stale home stayed: %v", err)
	}
	for _, p := range []string{at("git-home-link"), at("git-home-file"), at("other"), filepath.Join(outside, "keep")} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
}
