package runner

import (
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// LIMITS-IN-CONSOLE (D228, D233): how long an agent works is read from the console's value at the START of each run of a work run in a workspace: the next run counts the new value, a run
// that is on keeps the one it started with, and a read-only run never asks.

type workLimitsFn struct {
	mu    sync.Mutex
	turns int
	max   time.Duration
	asked []string
}

func (f *workLimitsFn) get(dir string) (int, time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, dir)
	return f.turns, f.max
}

func (f *workLimitsFn) set(turns int, max time.Duration) {
	f.mu.Lock()
	f.turns, f.max = turns, max
	f.mu.Unlock()
}

func (f *workLimitsFn) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

func TestAWorkRunTakesTheConsolesStepsAndTheNextRunTakesTheNewValueWithoutARestart(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	f := &workLimitsFn{turns: 640}
	h.ex.cfg.WorkLimitsOf = f.get
	spec := workSpec(t, h, w, "work", "key-console-lim-1")
	if got := argAfter(spec.Argv, "--max-turns"); got != "640" {
		t.Errorf("the console's steps: --max-turns %q, want 640", got)
	}
	if asked := f.calls(); len(asked) == 0 || !strings.Contains(asked[0], "sub") {
		t.Errorf("the value is asked of the run's own directory: %v", asked)
	}
	f.set(75, 0)
	h2, _, w2 := wsHarness(t, nil)
	h2.ex.cfg.WorkLimitsOf = f.get
	if got := argAfter(workSpec(t, h2, w2, "work", "key-console-lim-2").Argv, "--max-turns"); got != "75" {
		t.Errorf("the next run: --max-turns %q, want 75", got)
	}
	f.set(0, 0) // nothing set in the console: the configured value, as before
	h3, _, w3 := wsHarness(t, nil)
	h3.ex.cfg.WorkLimitsOf = f.get
	h3.ex.cfg.WorkMaxTurns = 450
	if got := argAfter(workSpec(t, h3, w3, "work", "key-console-lim-3").Argv, "--max-turns"); got != "450" {
		t.Errorf("no console value: --max-turns %q, want the configured 450", got)
	}
}

func TestAReadRunNeverAsksTheConsolesValue(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	f := &workLimitsFn{turns: 640, max: time.Hour}
	h.ex.cfg.WorkLimitsOf = f.get
	h.ex.cfg.MaxTurns = 20
	if got := argAfter(workSpec(t, h, w, "read", "key-console-lim-4").Argv, "--max-turns"); got != "20" {
		t.Errorf("a read run: --max-turns %q, want 20", got)
	}
	if n := len(f.calls()); n != 0 {
		t.Errorf("a read run asked the console's value %d times", n)
	}
}

func TestTheConsolesHoursAreTheWorkRunsWallClockCap(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	h.ex.cfg.WorkRunMax = time.Hour
	f := &workLimitsFn{max: 80 * time.Millisecond}
	h.ex.cfg.WorkLimitsOf = f.get
	fakeRights(h, "work")
	dir, _ := w.wsSession(t, "sub", rootUUID)
	x, _, err := h.send(rootUUID, "go", "key-console-lim-5")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, dir)
	c.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
	time.Sleep(400 * time.Millisecond)
	if !c.gotSignal(SigInt) {
		t.Error("the console's time did not end the run")
	}
	c.finish(Exit{Code: 0})
	h.wait(x.ID)
}

func TestTheLimitSentenceAndTheCapabilitiesSayTheConsolesValueAndARunKeepsTheOneItStartedWith(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	f := &workLimitsFn{turns: 7, max: 90 * time.Minute}
	h.ex.cfg.WorkLimitsOf = f.get
	fakeRights(h, "work")
	dir, _ := w.wsSession(t, "sub", rootUUID)
	x, _, err := h.send(rootUUID, "go", "key-console-lim-6")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, dir)
	c.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
	f.set(900, 20*time.Hour) // changed while the run is on: it does not count for this run
	c.emit(`{"type":"result","subtype":"error_max_turns","is_error":true,"num_turns":7,"session_id":"` + rootUUID + `","terminal_reason":"max_turns","total_cost_usd":0.5,"permission_denials":[]}`)
	c.finish(Exit{Code: 1})
	if y := h.wait(x.ID); y.StopReason != "limit_turns" || !strings.Contains(y.Error, "7 turns") {
		t.Errorf("%q %q", y.StopReason, y.Error)
	}
	if tn, mn := h.ex.RunLimitsOf(dir, true); tn != 900 || mn != 1200 {
		t.Errorf("what a session may use now: %d turns %d minutes, want 900 and 1200", tn, mn)
	}
	if tn, _ := h.ex.RunLimitsOf(dir, false); tn != h.ex.cfg.MaxTurns {
		t.Errorf("a read session: %d, want %d", tn, h.ex.cfg.MaxTurns)
	}
	if tn, mn := h.ex.RunLimits(true); tn != h.ex.cfg.WorkMaxTurns || mn != int(h.ex.cfg.WorkRunMax/time.Minute) {
		t.Errorf("without a directory the configured limits: %d %d (%s)", tn, mn, strconv.Itoa(h.ex.cfg.WorkMaxTurns))
	}
}

// A value outside what a run may have (D233: 1000 steps, a day) is not taken from the console: the configured one stays. The registry never stores one; this is the runner's own guard.
func TestAConsoleValueOutsideTheBoundsIsNotTakenAndTheConfiguredOneStays(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	f := &workLimitsFn{turns: 5000, max: 25 * time.Hour}
	h.ex.cfg.WorkLimitsOf = f.get
	h.ex.cfg.WorkMaxTurns, h.ex.cfg.WorkRunMax = 450, 4*time.Hour
	spec := workSpec(t, h, w, "work", "key-console-lim-7")
	if got := argAfter(spec.Argv, "--max-turns"); got != "450" {
		t.Errorf("--max-turns %q, want the configured 450", got)
	}
	if tn, mn, console := h.ex.RunLimitsFrom("/x/sub", true); tn != 450 || mn != 240 || console {
		t.Errorf("limits %d %d %v: a value out of bounds is not the console's", tn, mn, console)
	}
	f.set(800, 0) // steps alone, hours alone: each is the console's
	if tn, mn, console := h.ex.RunLimitsFrom("/x/sub", true); tn != 800 || mn != 240 || !console {
		t.Errorf("steps alone: %d %d %v", tn, mn, console)
	}
	f.set(0, 2*time.Hour)
	if tn, mn, console := h.ex.RunLimitsFrom("/x/sub", true); tn != 450 || mn != 120 || !console {
		t.Errorf("hours alone: %d %d %v", tn, mn, console)
	}
	f.set(1000, 24*time.Hour) // the bounds themselves are taken
	if tn, mn, console := h.ex.RunLimitsFrom("/x/sub", true); tn != 1000 || mn != 1440 || !console {
		t.Errorf("the bounds: %d %d %v", tn, mn, console)
	}
}
