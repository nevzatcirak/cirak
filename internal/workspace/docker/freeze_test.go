package docker

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// FREEZE (task #2749, D219 (1)): a running workspace is paused while the bundle of an agent's branch is made, and goes on after it. Nobody can write meanwhile, nothing is killed.

func pausePath(id workspace.ID, verb string) string {
	return "/containers/cirak-ws-" + string(id) + "/" + verb
}

func TestThePauseCallsAreTheWorkspacesOwnHarnessContainerAlone(t *testing.T) {
	for _, verb := range []string{"pause", "unpause"} {
		if !allowed("POST", pausePath(wsA, verb)) {
			t.Errorf("POST %s was refused", verb)
		}
		for _, bad := range []struct{ m, p string }{
			{"GET", pausePath(wsA, verb)}, {"DELETE", pausePath(wsA, verb)}, {"PUT", pausePath(wsA, verb)}, {"post", pausePath(wsA, verb)},
			{"POST", "/containers/cirak-px-" + string(wsA) + "/" + verb}, {"POST", "/containers/cirak-clean-" + string(wsA) + "/" + verb}, {"POST", "/containers/cirak-export-" + string(wsA) + "/" + verb},
			{"POST", "/containers/cirak-cn-" + string(wsA) + "/" + verb}, {"POST", "/containers/cirak-ws-" + string(wsA) + "-new/" + verb}, {"POST", "/containers/cirak-ws-" + string(wsA) + "-old/" + verb},
			{"POST", "/containers/other/" + verb}, {"POST", pausePath(wsA, verb) + "/"}, {"POST", pausePath(wsA, verb) + "x"}, {"POST", "/containers/cirak-ws-ws_x/" + verb},
			{"POST", "/containers/cirak-ws-" + string(wsA) + "/../" + verb},
		} {
			if allowed(bad.m, bad.p) {
				t.Errorf("%s %s was allowed", bad.m, bad.p)
			}
		}
	}
	for _, bad := range []string{"kill", "restart", "freeze", "thaw", "pauseall"} {
		if allowed("POST", pausePath(wsA, bad)) {
			t.Errorf("POST %s was allowed", bad)
		}
	}
}

func TestAPauseWithAQueryOrABodyIsRefusedBeforeItIsSent(t *testing.T) {
	r := newWorkRig(t, "work")
	for _, verb := range []string{"pause", "unpause"} {
		if err := r.p.eng.call(context.Background(), "POST", pausePath(wsA, verb), url.Values{"force": {"1"}}, nil, nil); err == nil {
			t.Errorf("%s with a query was sent", verb)
		}
		if err := r.p.eng.call(context.Background(), "POST", pausePath(wsA, verb), nil, map[string]any{"x": 1}, nil); err == nil {
			t.Errorf("%s with a body was sent", verb)
		}
	}
	if n := r.d.Count("POST", "/pause") + r.d.Count("POST", "/unpause"); n != 0 {
		t.Errorf("%d pause calls reached the daemon", n)
	}
	r.refusedWant = 4 // the four calls above were refused, as they should be
}

func bundleHook(r *execRig, scratch string, during func()) {
	r.p.bundleDir = scratch
	r.d.Bundle = func([]string, []map[string]any) int {
		if during != nil {
			during()
		}
		_ = os.WriteFile(filepath.Join(scratch, wsrun.BundleFile), []byte("B"), 0o600)
		return 0
	}
}

func bundleOnce(r *execRig, ctx context.Context) (BundleOutcome, error) {
	return r.p.Bundle(ctx, wsA, "a1", "-", 50, func(string) error { return nil })
}

func TestARunningWorkspaceIsPausedWhileTheBundleIsMadeAndGoesOnAfterIt(t *testing.T) {
	r := newWorkRig(t, "work")
	var during string
	bundleHook(r, t.TempDir(), func() { during = r.d.Containers[ContainerName(wsA)].State })
	note := &FreezeNote{}
	whileRead := ""
	out, err := r.p.Bundle(WithFreezeNote(context.Background(), note), wsA, "a1", "-", 50, func(string) error {
		whileRead = r.d.StateOf(ContainerName(wsA))
		return nil
	})
	if err != nil || out != BundleMade {
		t.Fatalf("outcome %v, err %v", out, err)
	}
	if whileRead != "running" {
		t.Errorf("the workspace was %q while the bundle was handed over: it must go on as soon as the helper has ended", whileRead)
	}
	if during != "paused" {
		t.Errorf("the workspace was %q while the helper ran, want paused", during)
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "running" {
		t.Errorf("after the bundle the workspace is %q, want running", got)
	}
	if r.d.Count("POST", "/pause") != 1 || r.d.Count("POST", "/unpause") != 1 {
		t.Errorf("pause %d, unpause %d, want one each", r.d.Count("POST", "/pause"), r.d.Count("POST", "/unpause"))
	}
	if r.d.Count("POST", "/containers/cirak-ws-"+string(wsA)+"/stop") != 0 || r.d.Count("POST", "/kill") != 0 {
		t.Error("the workspace was stopped or killed to make a bundle")
	}
	if !note.Paused || note.Millis < 0 {
		t.Errorf("the note %+v does not say the workspace was paused", note)
	}
}

func TestAStoppedWorkspaceIsNotPausedAndTheNoteSaysSo(t *testing.T) {
	r := stoppedExportRig(t)
	bundleHook(r, t.TempDir(), nil)
	note := &FreezeNote{}
	if out, err := bundleOnce(r, WithFreezeNote(context.Background(), note)); err != nil || out != BundleMade {
		t.Fatalf("%v %v", out, err)
	}
	if r.d.Count("POST", "/pause") != 0 || note.Paused || note.Millis != 0 {
		t.Errorf("a stopped workspace was paused: %d calls, note %+v", r.d.Count("POST", "/pause"), note)
	}
}

func TestTheWorkspaceGoesOnWhenTheHelperFailsOrTheRequestIsCancelled(t *testing.T) {
	r := newWorkRig(t, "work")
	r.p.bundleDir = t.TempDir()
	r.d.Bundle = func([]string, []map[string]any) int { return 1 } // a helper that fails: no bundle file, a storage failure
	if _, err := bundleOnce(r, context.Background()); err == nil {
		t.Fatal("a failed helper was taken for a bundle")
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "running" {
		t.Errorf("after a failed helper the workspace is %q", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.d.Bundle = func([]string, []map[string]any) int { cancel(); return 0 } // the request is cancelled while the helper runs
	_, _ = bundleOnce(r, ctx)
	if got := r.d.StateOf(ContainerName(wsA)); got != "running" {
		t.Errorf("after a cancelled request the workspace is %q: the unpause must not depend on the request's context", got)
	}
}

func TestADaemonThatCannotPauseLeavesTodaysAnswerAndTouchesNothing(t *testing.T) {
	r := newWorkRig(t, "work")
	bundleHook(r, t.TempDir(), func() { t.Error("the helper ran although the workspace could not be paused") })
	r.d.FailOn = "POST " + pausePath(wsA, "pause")
	_, err := bundleOnce(r, context.Background())
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonBusy {
		t.Fatalf("err %v, want workspace_busy (the answer of today)", err)
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "running" {
		t.Errorf("workspace %q", got)
	}
	if r.d.Count("POST", "/containers/cirak-export-") != 0 || r.d.Count("POST", "/unpause") != 0 {
		t.Error("a helper was made or an unpause sent after a pause that did not happen")
	}
	if r.p.frozenCount() != 0 {
		t.Error("a hold was left after a pause that failed")
	}
}

func TestAnUnpauseThatFailsIsTriedAgainUntilTheWorkspaceGoesOn(t *testing.T) {
	r := newWorkRig(t, "work")
	r.p.unfreezeEvery = 5 * time.Millisecond
	bundleHook(r, t.TempDir(), nil)
	r.d.FailOn, r.d.FailOnFirst = "POST "+pausePath(wsA, "unpause"), 2
	if out, err := bundleOnce(r, context.Background()); err != nil || out != BundleMade {
		t.Fatalf("%v %v", out, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.d.StateOf(ContainerName(wsA)) != "running" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "running" {
		t.Fatalf("the workspace stayed %q after an unpause that failed twice", got)
	}
	if n := r.d.Count("POST", "/unpause"); n != 3 {
		t.Errorf("%d unpause calls, want 3 (two that failed and one that worked)", n)
	}
	for r.p.frozenCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if r.p.frozenCount() != 0 {
		t.Error("the hold stayed after the workspace went on")
	}
}

func TestAFreezeThatIsNotEndedIsEndedAtItsLongestTime(t *testing.T) {
	r := newWorkRig(t, "work")
	r.p.freezeMax = 40 * time.Millisecond
	hold, err := r.p.freeze(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "paused" {
		t.Fatalf("not paused: %q", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.d.StateOf(ContainerName(wsA)) != "running" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "running" {
		t.Fatalf("a freeze that nobody ended is still %q", got)
	}
	hold.release() // a late release is harmless
	if n := r.d.Count("POST", "/unpause"); n != 1 {
		t.Errorf("%d unpause calls, want exactly one (the timer's; the late release adds none)", n)
	}
}

func TestAFrozenWorkspaceCannotBeStoppedStartedOrFrozenAgain(t *testing.T) {
	r := newWorkRig(t, "work")
	hold, err := r.p.freeze(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	busy := func(what string, err error) {
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != workspace.ReasonBusy {
			t.Errorf("%s while frozen: %v, want workspace_busy", what, err)
		}
	}
	busy("Stop", r.p.Stop(context.Background(), wsA))
	busy("Start", r.p.Start(context.Background(), wsA))
	_, err2 := r.p.freeze(context.Background(), wsA)
	busy("a second freeze", err2)
	if n := r.d.Count("POST", pausePath(wsA, "pause")); n != 1 {
		t.Errorf("%d pause calls, want one: a second freeze asks the daemon nothing", n)
	}
	if r.d.Count("POST", "/containers/cirak-ws-"+string(wsA)+"/stop") != 0 {
		t.Error("a stop reached the daemon while the workspace was frozen")
	}
	hold.release()
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Errorf("Stop after the release: %v", err)
	}
}

func TestTheStartOfTheBridgeEndsTheFreezeAKilledBridgeLeft(t *testing.T) {
	r := newWorkRig(t, "work")
	r.d.Containers[ContainerName(wsA)].State = "paused" // a Bridge that was killed between pause and unpause
	// another Bridge's paused workspace and a container that is no workspace's are left alone
	r.d.Containers["cirak-ws-"+string(wsB)] = &dockerfake.Container{Name: "cirak-ws-" + string(wsB), Labels: map[string]string{"cirak.workspace": string(wsB), "cirak.bridge": "another"}, State: "paused"}
	// this Bridge's own paused proxy (not a harness container) and its running workspace are left alone and not counted
	r.d.Containers["cirak-px-"+string(wsB)] = &dockerfake.Container{Name: "cirak-px-" + string(wsB), Labels: map[string]string{"cirak.workspace": string(wsB), "cirak.bridge": r.p.cfg.BridgeID}, State: "paused"}
	r.d.Containers["cirak-ws-ws_cccccccccccccccccccccccccc"] = &dockerfake.Container{Name: "cirak-ws-ws_cccccccccccccccccccccccccc", Labels: map[string]string{"cirak.workspace": "ws_cccccccccccccccccccccccccc", "cirak.bridge": r.p.cfg.BridgeID}, State: "running"}
	n, err := r.p.RecoverFrozen(context.Background())
	if got := r.d.StateOf("cirak-px-" + string(wsB)); got != "paused" {
		t.Errorf("a paused proxy was thawed: %q", got)
	}
	if c := r.d.Count("POST", "/unpause"); c != 1 {
		t.Errorf("%d unpause calls, want exactly one (the workspace's own)", c)
	}
	if err != nil || n != 1 {
		t.Fatalf("recovered %d, err %v, want 1", n, err)
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "running" {
		t.Errorf("this Bridge's paused workspace is %q", got)
	}
	if got := r.d.StateOf("cirak-ws-" + string(wsB)); got != "paused" {
		t.Errorf("another Bridge's workspace was touched: %q", got)
	}
}

func TestAHelperThatNeverEndsEndsBeforeTheFreezeDoesAndTheWorkspaceGoesOn(t *testing.T) {
	r := newWorkRig(t, "work")
	r.p.cfg.ExportTimeout = 3 * time.Second
	r.p.freezeMax = 400 * time.Millisecond
	r.p.bundleDir = t.TempDir()
	r.d.Bundle = func([]string, []map[string]any) int { return -1 } // the helper does not end
	started := time.Now()
	_, err := bundleOnce(r, context.Background())
	if err == nil {
		t.Fatal("a helper that never ended was taken for a bundle")
	}
	if took := time.Since(started); took > 1500*time.Millisecond {
		t.Errorf("the helper was waited for %v: while frozen its bound is the freeze's, not the export's", took)
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "running" {
		t.Errorf("workspace %q after a helper that never ended", got)
	}
}

func TestAnUnpauseThatFailsKeepsTheHoldSoThatStopStaysRefused(t *testing.T) {
	r := newWorkRig(t, "work")
	r.p.unfreezeEvery = 200 * time.Millisecond
	bundleHook(r, t.TempDir(), nil)
	r.d.FailOn, r.d.FailOnFirst = "POST "+pausePath(wsA, "unpause"), 1
	if _, err := bundleOnce(r, context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "paused" || !r.p.isFrozen(wsA) {
		t.Fatalf("right after an unpause that failed: %q, held %v: the workspace is still paused and the hold must stay", got, r.p.isFrozen(wsA))
	}
	var we *workspace.Error
	if err := r.p.Stop(context.Background(), wsA); !errors.As(err, &we) || we.Reason != workspace.ReasonBusy {
		t.Errorf("Stop of a workspace whose unpause failed: %v, want workspace_busy", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.p.isFrozen(wsA) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := r.d.StateOf(ContainerName(wsA)); got != "running" {
		t.Errorf("the retry never made the workspace go on: %q", got)
	}
}

// FREEZE-60 (task #2914, D238): the longest freeze is 60 s, the helper's bound while frozen is 7/8 of it, and both are shorter than the default no-progress threshold of a run, so a freeze that
// ran to its limit is never read as a stalled run (E's #2900 DQ 1).
func TestTheLongestFreezeIsSixtySecondsTheHelpersBoundIsSevenEighthsAndBothAreUnderTheNoProgressDefault(t *testing.T) {
	if maxFreeze != 60*time.Second {
		t.Errorf("maxFreeze = %v, want 60s (D238)", maxFreeze)
	}
	r := newWorkRig(t, "work")
	if r.p.freezeLimit() != maxFreeze {
		t.Errorf("the limit in use is %v", r.p.freezeLimit())
	}
	for _, c := range []struct{ timeout, limit, want time.Duration }{
		{10 * time.Minute, maxFreeze, 52500 * time.Millisecond}, // an export bound of minutes is cut to 7/8 of the freeze
		{30 * time.Second, maxFreeze, 30 * time.Second},         // a shorter bound is kept
		{52500 * time.Millisecond, maxFreeze, 52500 * time.Millisecond},
		{52501 * time.Millisecond, maxFreeze, 52500 * time.Millisecond},
		{time.Hour, 400 * time.Millisecond, 350 * time.Millisecond},
	} {
		if got := frozenBound(c.timeout, c.limit); got != c.want {
			t.Errorf("frozenBound(%v, %v) = %v, want %v", c.timeout, c.limit, got, c.want)
		}
	}
	if floor := time.Duration(execution.DefaultNoProgressS) * time.Second; maxFreeze >= floor {
		t.Errorf("the freeze (%v) is not shorter than the default no-progress threshold (%v): a freeze to its limit would read as a stalled run", maxFreeze, floor)
	}
}
