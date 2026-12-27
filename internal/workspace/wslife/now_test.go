package wslife

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

const wsB workspace.ID = "ws_bbcdefghijklmnopqrstuvwxyz"

// ADR-038 A6 TF1a (task #1752): the two calls behind the console's Start and Stop buttons. Both are the manager's own transitions: StartNow is the autostart without a prompt (the same
// cap, the same health check, the same audit lines), StopNow is the idle stop without the idle time and with the same evidence (D112 DQ-3 (a): a workspace with a run is not stopped).

func TestStartNowStartsAStoppedWorkspaceAndAnswersOnlyAfterTheHealthCheck(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.health = []error{errors.New("not yet"), errors.New("not yet")}
	if err := w.m.StartNow(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	firstOK, healths := -1, 0
	for i, l := range w.log {
		if l == "health" {
			healths++
			if healths == 3 {
				firstOK = i
			}
		}
	}
	if iStart := indexOf(w.log, "start"); iStart < 0 || firstOK < iStart {
		t.Fatalf("order %v: the answer must follow a healthy check", w.log)
	}
	if w.status_(wsA) != workspace.StatusRunning {
		t.Fatalf("status %s", w.status_(wsA))
	}
	if len(w.audit) != 2 || w.audit[0] != "attempt start  operator_start" || w.audit[1] != "result start done operator_start" {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestStartNowIsCountedAgainstTheSameStartsPerHourAsAPrompt(t *testing.T) {
	w := newWorld(t, Config{WorkspaceStartPerHour: 2})
	ctx := context.Background()
	w.add(wsA, workspace.StatusStopped, time.Hour)
	if err := w.m.Prompt(ctx, wsA, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	w.add(wsA, workspace.StatusStopped, time.Hour)
	if err := w.m.StartNow(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	w.add(wsA, workspace.StatusStopped, time.Hour)
	starts, lines := w.has("start"), len(w.audit)
	err := w.m.StartNow(ctx, wsA)
	wantReason(t, err, workspace.CodeUpstream, workspace.ReasonQuota)
	if w.has("start") != starts {
		t.Fatal("the capped start was sent")
	}
	if len(w.audit) != lines+1 || w.audit[len(w.audit)-1] != "refused start refused start_cap" {
		t.Fatalf("audit %q: a refused start is one line", w.audit)
	}
	w.now = w.now.Add(61 * time.Minute)
	if err := w.m.StartNow(ctx, wsA); err != nil {
		t.Fatalf("after the hour: %v", err)
	}
}

func TestStartNowThatIsNotHealthyLeavesTheWorkspaceStoppedAndFailed(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	for i := 0; i < 400; i++ {
		w.health = append(w.health, errors.New("no"))
	}
	err := w.m.StartNow(context.Background(), wsA)
	wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if w.status_(wsA) != workspace.StatusFailed || w.has("stop") != 1 {
		t.Fatalf("status %s log %v", w.status_(wsA), w.log)
	}
	if len(w.audit) != 2 || w.audit[1] != "result start failed health_failed" {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestStartNowOfADormantOrUnknownWorkspaceStartsNothing(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusDormant, time.Hour)
	wantReason(t, w.m.StartNow(context.Background(), wsA), workspace.CodeForbidden, ReasonDormant)
	wantReason(t, w.m.StartNow(context.Background(), wsB), workspace.CodeForbidden, workspace.ReasonUnknown)
	w.add(wsB, workspace.StatusFailed, time.Hour)
	wantReason(t, w.m.StartNow(context.Background(), wsB), workspace.CodeUpstream, workspace.ReasonUnavailable)
	if w.has("start") != 0 || len(w.audit) != 0 {
		t.Fatalf("log %v audit %q", w.log, w.audit)
	}
}

func TestStartNowOfARunningWorkspaceDoesNothing(t *testing.T) {
	w := newWorld(t, Config{WorkspaceStartPerHour: 1})
	w.add(wsA, workspace.StatusRunning, time.Hour)
	for i := 0; i < 3; i++ {
		if err := w.m.StartNow(context.Background(), wsA); err != nil {
			t.Fatal(err)
		}
	}
	if w.has("start") != 0 || len(w.audit) != 0 || w.has("health") != 0 {
		t.Fatalf("log %v audit %q: a workspace that runs is not started, counted or audited", w.log, w.audit)
	}
}

func TestStartNowChecksARunningWorkspaceTheRecordCallsStopped(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.status[wsA] = workspace.StatusRunning // the daemon's word
	if err := w.m.StartNow(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if w.has("health") == 0 || w.has("start") != 0 || w.status_(wsA) != workspace.StatusRunning {
		t.Fatalf("log %v status %s", w.log, w.status_(wsA))
	}
	if len(w.audit) != 2 || w.audit[0] != "attempt start  health_recheck" {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestStartNowWithoutAnAuditLineStartsNothing(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.auditErr["attempt"] = errors.New("disk full")
	if err := w.m.StartNow(context.Background(), wsA); err == nil || w.has("start") != 0 {
		t.Fatalf("err %v log %v", err, w.log)
	}
}

func TestTwoStartNowCallsStartOnce(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.startDelay = 40 * time.Millisecond
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.m.StartNow(context.Background(), wsA); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if w.has("start") != 1 {
		t.Fatalf("log %v", w.log)
	}
}

// ---- StopNow ----

func TestStopNowStopsAnIdleWorkspaceAtOnceWhateverTheIdleTime(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 600})
	w.add(wsA, workspace.StatusRunning, time.Minute) // used a minute ago: the idle rule would wait
	w.act[wsA] = Activity{LastActive: w.now.Add(-time.Minute)}
	if err := w.m.StopNow(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if w.has("stop") != 1 || w.status_(wsA) != workspace.StatusStopped {
		t.Fatalf("log %v status %s", w.log, w.status_(wsA))
	}
	if len(w.audit) != 2 || w.audit[0] != "attempt stop  operator_stop" || w.audit[1] != "result stop done operator_stop" {
		t.Fatalf("audit %q", w.audit)
	}
	if i := indexOf(w.log, "audit attempt stop"); i < 0 || i > indexOf(w.log, "stop") {
		t.Fatalf("the intent line must come before the stop: %v", w.log)
	}
}

func TestStopNowRefusesWhileAnythingHoldsTheWorkspaceAndStopsNothing(t *testing.T) {
	for name, set := range map[string]func(*world){
		"an execution running":              func(w *world) { w.act[wsA] = Activity{Running: 1} },
		"an execution submitting":           func(w *world) { w.act[wsA] = Activity{Submitting: 1} },
		"an execution waiting for approval": func(w *world) { w.act[wsA] = Activity{WaitingForPermission: 1} },
		"an execution of unknown state":     func(w *world) { w.act[wsA] = Activity{Unknown: 1} },
		"a held guard":                      func(w *world) { w.act[wsA] = Activity{GuardHeld: true} },
		"an attached human":                 func(w *world) { w.humans[wsA] = 1 },
		"attachment that cannot be read":    func(w *world) { w.reliable = false },
		"attachment that fails":             func(w *world) { w.humErr = errors.New("daemon") },
		"evidence that fails":               func(w *world) { w.actErr = errors.New("store") },
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusRunning, 5*time.Hour)
		set(w)
		err := w.m.StopNow(context.Background(), wsA)
		var we *workspace.Error
		if !errors.As(err, &we) || we.Code != workspace.CodeForbidden || we.Reason != workspace.ReasonBusy {
			t.Errorf("%s: %v", name, err)
		}
		if w.has("stop") != 0 || w.status_(wsA) != workspace.StatusRunning {
			t.Errorf("%s: stopped (log %v)", name, w.log)
		}
		if len(w.audit) != 1 || w.audit[0] != "refused stop refused busy" {
			t.Errorf("%s: audit %q", name, w.audit)
		}
	}
}

func TestStopNowWithoutEvidenceStopsNothing(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.m.d.Evidence, w.m.d.Humans = nil, nil
	wantReason(t, w.m.StopNow(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonBusy)
	if w.has("stop") != 0 {
		t.Fatal("stopped")
	}
}

func TestStopNowReadsTheEvidenceAgainAfterTheIntentLine(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.actSeq = []Activity{{}, {Running: 1}} // idle at the first look, a run by the second
	wantReason(t, w.m.StopNow(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonBusy)
	if w.has("stop") != 0 || len(w.audit) != 2 || w.audit[1] != "result stop failed became_busy" {
		t.Fatalf("log %v audit %q", w.log, w.audit)
	}
}

func TestStopNowThatFailsIsUnavailableAndAuditedAsFailed(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.stopErr = errors.New("daemon down")
	wantReason(t, w.m.StopNow(context.Background(), wsA), workspace.CodeUpstream, workspace.ReasonUnavailable)
	if len(w.audit) != 2 || w.audit[1] != "result stop failed stop_failed" {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestStopNowOfAWorkspaceThatIsNotRunningDoesNothing(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.add(wsB, workspace.StatusDormant, time.Hour)
	for _, id := range []workspace.ID{wsA, wsB} {
		if err := w.m.StopNow(context.Background(), id); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if w.has("stop") != 0 || len(w.audit) != 0 {
		t.Fatalf("log %v audit %q", w.log, w.audit)
	}
	wantReason(t, w.m.StopNow(context.Background(), "ws_nobody"), workspace.CodeForbidden, workspace.ReasonUnknown)
}

func TestStopNowWithoutAnAuditLineStopsNothing(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.auditErr["attempt"] = errors.New("disk full")
	if err := w.m.StopNow(context.Background(), wsA); err == nil || w.has("stop") != 0 {
		t.Fatalf("err %v log %v", err, w.log)
	}
}

// FIX-1821 (R1821-C P2-1, R1820-E P2-1): a start guard refuses to start a stopped workspace whose seed is not finished (a workspace that was created and not yet seeded cannot be
// seeded once it has run). The guard is asked in the one place every start passes, before the cap, the daemon and the health check; the refusal is a closed word and an audit line, and
// nothing the guard said is passed on.
func TestAStartGuardRefusesBeforeTheCapTheDaemonAndTheHealthCheck(t *testing.T) {
	w := newWorld(t, Config{WorkspaceStartPerHour: 1})
	ctx := context.Background()
	w.add(wsA, workspace.StatusStopped, time.Hour)
	var asked []workspace.ID
	guardErr := errors.New("/srv/clone/secret-path says no")
	w.m.d.StartGuard = func(_ context.Context, id workspace.ID) error { asked = append(asked, id); return guardErr }
	for name, call := range map[string]func() error{
		"StartNow": func() error { return w.m.StartNow(ctx, wsA) },
		"Prompt": func() error {
			return w.m.Prompt(ctx, wsA, func(context.Context) error { t.Error("a prompt was sent"); return nil })
		},
	} {
		err := call()
		wantReason(t, err, workspace.CodeForbidden, ReasonNotSeeded)
		if err != nil && strings.Contains(err.Error(), "secret-path") {
			t.Errorf("%s: the guard's text reached the caller: %v", name, err)
		}
	}
	if len(asked) != 2 || asked[0] != wsA {
		t.Fatalf("asked %v", asked)
	}
	if w.has("start") != 0 || w.has("health") != 0 || w.status_(wsA) != workspace.StatusStopped {
		t.Fatalf("log %v status %s: a refused start reached the daemon", w.log, w.status_(wsA))
	}
	if len(w.audit) != 2 || w.audit[0] != "refused start refused not_seeded" || w.audit[1] != "refused start refused not_seeded" {
		t.Fatalf("audit %q", w.audit)
	}
	// the refusals did not use the cap (one start an hour): with the guard gone the start goes through
	w.m.d.StartGuard = nil
	if err := w.m.StartNow(ctx, wsA); err != nil {
		t.Fatalf("after the guard: %v", err)
	}
}

// A workspace that already runs needs no start, so the guard is not asked: a seed cannot be undone by a call that starts nothing.
func TestAStartGuardIsNotAskedForAWorkspaceThatRuns(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, time.Hour)
	asked := 0
	w.m.d.StartGuard = func(context.Context, workspace.ID) error { asked++; return errors.New("no") }
	if err := w.m.StartNow(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if asked != 0 {
		t.Fatalf("asked %d times", asked)
	}
}

// JOIN-SEED, D120: the wake of a dormant workspace starts the container too, so it asks the same guard, before it unarchives anything or starts anything; a refused wake is the closed
// word and an audit line.
func TestAStartGuardRefusesAWakeBeforeAnythingIsUnarchivedOrStarted(t *testing.T) {
	w := newWorld(t, Config{})
	ctx := context.Background()
	w.add(wsA, workspace.StatusDormant, time.Hour)
	var asked []workspace.ID
	w.m.d.StartGuard = func(_ context.Context, id workspace.ID) error {
		asked = append(asked, id)
		return errors.New("/srv/clone/secret-path says no")
	}
	err := w.m.Wake(ctx, wsA)
	wantReason(t, err, workspace.CodeForbidden, ReasonNotSeeded)
	if err != nil && strings.Contains(err.Error(), "secret-path") {
		t.Errorf("the guard's text reached the caller: %v", err)
	}
	if len(asked) != 1 || asked[0] != wsA || w.has("start") != 0 || w.has("unarchive") != 0 || w.status_(wsA) != workspace.StatusDormant {
		t.Fatalf("asked %v log %v status %s", asked, w.log, w.status_(wsA))
	}
	if len(w.audit) != 1 || w.audit[0] != "refused wake refused not_seeded" {
		t.Fatalf("audit %q", w.audit)
	}
	w.m.d.StartGuard = nil
	if err := w.m.Wake(ctx, wsA); err != nil {
		t.Fatalf("after the guard: %v", err)
	}
}

// ---- STOP-BTN (task #2123): the record follows the daemon, and Stop anyway ----

// A container stopped by hand, by a reboot or by an OOM kill leaves its record `running`: the daemon's word wins, and the record is brought to it (its memory then no longer counts).
func TestStopNowOfAContainerTheDaemonSaysIsStoppedBringsTheRecordToTheDaemonsWord(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.status[wsA] = workspace.StatusStopped // stopped behind the record's back
	if err := w.m.StopNow(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if w.has("stop") != 0 {
		t.Errorf("a stop was sent to a container the daemon says is stopped: %v", w.log)
	}
	if w.status_(wsA) != workspace.StatusStopped {
		t.Errorf("the record still says %s", w.status_(wsA))
	}
	if len(w.audit) != 2 || w.audit[0] != "attempt stop  daemon_stopped" || w.audit[1] != "result stop done daemon_stopped" {
		t.Errorf("audit %q", w.audit)
	}
}

func TestTheTickBringsARunningRecordOfAStoppedContainerToTheDaemonsWordAtOnce(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 1440})
	w.add(wsA, workspace.StatusRunning, time.Minute) // used a minute ago: the idle rule would wait a day
	w.status[wsA] = workspace.StatusStopped
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusStopped || w.has("stop") != 0 {
		t.Errorf("record %s log %v", w.status_(wsA), w.log)
	}
	// a record that agrees with its container is left alone
	w2 := newWorld(t, Config{IdleStopMinutes: 1440})
	w2.add(wsA, workspace.StatusRunning, time.Minute)
	_ = w2.m.Tick(context.Background())
	if w2.status_(wsA) != workspace.StatusRunning || len(w2.audit) != 0 {
		t.Errorf("a running container: record %s audit %q", w2.status_(wsA), w2.audit)
	}
}

func TestStopAnywayStopsWhatOnlyUnreadableOrForeignEvidenceHolds(t *testing.T) {
	for name, set := range map[string]func(*world){
		"an attached human or an old release's agent": func(w *world) { w.humans[wsA] = 1 },
		"attachment that cannot be read":              func(w *world) { w.reliable = false },
		"attachment that fails":                       func(w *world) { w.humErr = errors.New("daemon") },
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusRunning, 5*time.Hour)
		set(w)
		wantReason(t, w.m.StopNow(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonBusy) // the plain Stop still refuses it
		before := len(w.audit)
		if err := w.m.StopAnyway(context.Background(), wsA); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if w.has("stop") != 1 || w.status_(wsA) != workspace.StatusStopped {
			t.Errorf("%s: log %v status %s", name, w.log, w.status_(wsA))
		}
		if got := w.audit[before:]; len(got) != 2 || got[0] != "attempt stop  operator_stop_anyway" || got[1] != "result stop done operator_stop_anyway" {
			t.Errorf("%s: audit %q", name, got)
		}
	}
}

// A run of the Bridge's own is never stopped by it: an execution, a submit, a wait for approval, an unknown end, a held guard, evidence of the Bridge that cannot be read.
func TestStopAnywayNeverStopsWhatTheBridgeItselfRuns(t *testing.T) {
	for name, set := range map[string]func(*world){
		"an execution running":              func(w *world) { w.act[wsA] = Activity{Running: 1} },
		"an execution submitting":           func(w *world) { w.act[wsA] = Activity{Submitting: 1} },
		"an execution waiting for approval": func(w *world) { w.act[wsA] = Activity{WaitingForPermission: 1} },
		"an execution of unknown state":     func(w *world) { w.act[wsA] = Activity{Unknown: 1} },
		"a held guard":                      func(w *world) { w.act[wsA] = Activity{GuardHeld: true} },
		"evidence that fails":               func(w *world) { w.actErr = errors.New("store") },
		"a run and an attached human":       func(w *world) { w.act[wsA] = Activity{Running: 1}; w.humans[wsA] = 3 },
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusRunning, 5*time.Hour)
		set(w)
		wantReason(t, w.m.StopAnyway(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonInUse)
		if w.has("stop") != 0 || w.status_(wsA) != workspace.StatusRunning {
			t.Errorf("%s: stopped (log %v)", name, w.log)
		}
		if len(w.audit) != 1 || w.audit[0] != "refused stop refused in_use" {
			t.Errorf("%s: audit %q", name, w.audit)
		}
	}
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.m.d.Evidence = nil
	wantReason(t, w.m.StopAnyway(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonInUse)
	if w.has("stop") != 0 {
		t.Error("stopped without any evidence of the Bridge's own runs")
	}
}

func TestStopAnywayReadsTheBridgesRunsAgainAfterTheIntentLine(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.actSeq = []Activity{{}, {Running: 1}} // none at the first look, a run by the second
	wantReason(t, w.m.StopAnyway(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonInUse)
	if w.has("stop") != 0 || len(w.audit) != 2 || w.audit[1] != "result stop failed became_busy" {
		t.Fatalf("log %v audit %q", w.log, w.audit)
	}
}

func TestStopAnywayOfAWorkspaceThatIsNotRunningOrWhoseContainerIsStoppedDoesNothingMore(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	if err := w.m.StopAnyway(context.Background(), wsA); err != nil || w.has("stop") != 0 || len(w.audit) != 0 {
		t.Fatalf("err %v log %v audit %q", err, w.log, w.audit)
	}
	w.add(wsB, workspace.StatusRunning, time.Hour)
	w.status[wsB] = workspace.StatusStopped
	if err := w.m.StopAnyway(context.Background(), wsB); err != nil || w.status_(wsB) != workspace.StatusStopped || w.has("stop") != 0 {
		t.Fatalf("err %v status %s log %v", err, w.status_(wsB), w.log)
	}
	wantReason(t, w.m.StopAnyway(context.Background(), "ws_nobody"), workspace.CodeForbidden, workspace.ReasonUnknown)
}

func TestStopAnywayThatFailsIsUnavailableAndWithoutAnAuditLineStopsNothing(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.stopErr = errors.New("daemon down")
	wantReason(t, w.m.StopAnyway(context.Background(), wsA), workspace.CodeUpstream, workspace.ReasonUnavailable)
	if len(w.audit) != 2 || w.audit[1] != "result stop failed stop_failed" {
		t.Fatalf("audit %q", w.audit)
	}
	w2 := newWorld(t, Config{})
	w2.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w2.auditErr["attempt"] = errors.New("disk full")
	if err := w2.m.StopAnyway(context.Background(), wsA); err == nil || w2.has("stop") != 0 {
		t.Fatalf("err %v log %v", err, w2.log)
	}
}

// START-23-2: Stopped is one read of the daemon's status: it changes nothing, takes no lock, and a daemon that cannot answer is not "stopped"
func TestStoppedIsOneReadOfTheDaemonsStatusThatTakesNoLockAndChangesNothing(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.add(wsB, workspace.StatusRunning, time.Hour)
	ctx := context.Background()
	release := w.m.lock(wsA) // another transition of the workspace is in progress
	defer release()
	if !w.m.Stopped(ctx, wsA) {
		t.Error("a stopped workspace is not Stopped")
	}
	if w.m.Stopped(ctx, wsB) {
		t.Error("a running workspace is Stopped")
	}
	w.mu.Lock()
	w.statusErr = errors.New("the daemon does not answer")
	w.mu.Unlock()
	if w.m.Stopped(ctx, wsA) {
		t.Error("a daemon that cannot answer is not a stopped workspace")
	}
	w.mu.Lock()
	log, audit := len(w.log), len(w.audit)
	w.mu.Unlock()
	if log != 0 || audit != 0 {
		t.Errorf("Stopped did something: %v %v", w.log, w.audit)
	}
}
