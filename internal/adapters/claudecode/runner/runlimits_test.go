package runner

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// RUN-LIMITS (#2773, D224 (1)): a run with rights "work" in a workspace's container takes the worker's limits (300 turns, 3 h by default), not the read-only question's (20 turns, 15
// minutes). A read-only run is what it was.

func workSpec(t *testing.T, h *dynHarness, w *wsWorld, rights, key string) Spec {
	t.Helper()
	fakeRights(h, rights)
	dir, _ := w.wsSession(t, "sub", rootUUID)
	x, _, err := h.send(rootUUID, "go", key)
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, dir)
	c.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
	c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	c.finish(Exit{Code: 0})
	h.wait(x.ID)
	h.sp.mu.Lock()
	defer h.sp.mu.Unlock()
	return h.sp.specs[0]
}

func TestAWorkRunTakesTheWorkersTurnsAndAReadRunKeepsTheQuestions(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	h.ex.cfg.MaxTurns = 20
	spec := workSpec(t, h, w, "work", "key-limits-00001")
	if got := argAfter(spec.Argv, "--max-turns"); got != strconv.Itoa(claudecode.WorkerMaxTurnsDefault) {
		t.Errorf("a work run: --max-turns %q, want the worker default %d", got, claudecode.WorkerMaxTurnsDefault)
	}
	h2, _, w2 := wsHarness(t, nil)
	h2.ex.cfg.MaxTurns = 20
	if got := argAfter(workSpec(t, h2, w2, "read", "key-limits-00002").Argv, "--max-turns"); got != "20" {
		t.Errorf("a read run: --max-turns %q, want 20", got)
	}
	h3, _, w3 := wsHarness(t, nil)
	h3.ex.cfg.WorkMaxTurns, h3.ex.cfg.WorkMaxBudgetUSD = 450, "7.50"
	spec = workSpec(t, h3, w3, "work", "key-limits-00003")
	if got := argAfter(spec.Argv, "--max-turns"); got != "450" {
		t.Errorf("a work run with its own value: --max-turns %q", got)
	}
	if got := argAfter(spec.Argv, "--max-budget-usd"); got != "7.50" {
		t.Errorf("a work run with a budget: %q", got)
	}
}

func TestAWorkRunsWallClockCapIsTheWorkersAndAReadRunsIsTheQuestions(t *testing.T) {
	for _, tc := range []struct {
		rights string
		capped bool
	}{{"work", false}, {"read", true}} {
		h, _, w := wsHarness(t, nil)
		h.ex.cfg.RunMax, h.ex.cfg.WorkRunMax = 80*time.Millisecond, time.Hour
		fakeRights(h, tc.rights)
		dir, _ := w.wsSession(t, "sub", rootUUID)
		x, _, err := h.send(rootUUID, "go", "key-limits-0001"+tc.rights[:1])
		if err != nil {
			t.Fatal(err)
		}
		c := h.sp.child(t, dir)
		if tc.rights == "work" {
			c.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
		} else {
			c.emit(initFor(rootUUID, "/work/sub"))
		}
		time.Sleep(400 * time.Millisecond)
		got := c.gotSignal(SigInt)
		if got != tc.capped {
			t.Errorf("%s run: interrupted by the cap = %v, want %v", tc.rights, got, tc.capped)
		}
		c.finish(Exit{Code: 0})
		h.wait(x.ID)
	}
}

// Item 3: a run that ends at a limit has its own word in stop_reason (the state stays what it was: failed, or unknown for the clock), and its error says the limit, that the work is
// kept and how to go on.
func TestARunThatEndsAtALimitHasItsOwnWord(t *testing.T) {
	for _, tc := range []struct {
		name, subtype, reason string
		want                  []string
	}{
		{"turns", "error_max_turns", "limit_turns", []string{"ERROR_MAX_TURNS", "20 turns", "kept in the agent's copy", "send another prompt"}},
		{"budget", "error_max_budget_usd", "limit_budget", []string{"ERROR_MAX_BUDGET_USD", "budget", "kept in the agent's copy", "send another prompt"}},
	} {
		h := newHarness(t, func(c *Config, _ *claudecode.StoreConfig) { c.MaxTurns = 20 })
		x := h.mustSend(1, "p", "key-limit-"+tc.name+"-1")
		c := h.next(1)
		c.emit(h.initLine(1))
		c.emit(h.resultLine(1, map[string]any{"subtype": tc.subtype, "is_error": true, "terminal_reason": "max_turns"}))
		c.finish(Exit{Code: 1})
		x = h.wait(x.ID)
		if x.State != "failed" || x.StopReason != tc.reason {
			t.Fatalf("%s: state %q stop_reason %q (%q)", tc.name, x.State, x.StopReason, x.Error)
		}
		for _, w := range tc.want {
			if !strings.Contains(x.Error, w) {
				t.Errorf("%s: error %q lacks %q", tc.name, x.Error, w)
			}
		}
	}
	// an ordinary failure has no limit word
	h := newHarness(t, nil)
	x := h.mustSend(1, "p", "key-limit-other-1")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.resultLine(1, map[string]any{"subtype": "error_during_execution", "is_error": true}))
	c.finish(Exit{Code: 1})
	if x = h.wait(x.ID); x.StopReason != "" {
		t.Errorf("an ordinary failure says %q", x.StopReason)
	}
}

func TestTheWallClockCapIsALimitStopToo(t *testing.T) {
	h := newHarness(t, func(c *Config, _ *claudecode.StoreConfig) { c.RunMax = 60 * time.Millisecond })
	x := h.mustSend(1, "p", "key-limit-cap-0001")
	c := h.next(1)
	c.emit(h.initLine(1))
	if !c.gotSignal(SigInt) {
		t.Fatal("the cap did not interrupt")
	}
	x = h.wait(x.ID)
	if x.State != "unknown" || x.StopReason != "limit_time" || !strings.Contains(x.Error, "time limit") || !strings.Contains(x.Error, "send another prompt") {
		t.Fatalf("%q %q %q", x.State, x.StopReason, x.Error)
	}
}

func TestTheLimitSentenceOfAWorkRunNamesTheWorkersTurnsAndExecutorSaysBoth(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	h.ex.cfg.MaxTurns, h.ex.cfg.WorkMaxTurns = 20, 300
	fakeRights(h, "work")
	dir, _ := w.wsSession(t, "sub", rootUUID)
	x, _, err := h.send(rootUUID, "go", "key-limits-sent-01")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, dir)
	c.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
	c.emit(`{"type":"result","subtype":"error_max_turns","is_error":true,"num_turns":300,"session_id":"` + rootUUID + `","terminal_reason":"max_turns","total_cost_usd":0.5,"permission_denials":[]}`)
	c.finish(Exit{Code: 1})
	if y := h.wait(x.ID); y.StopReason != "limit_turns" || !strings.Contains(y.Error, "300 turns") {
		t.Errorf("%q %q", y.StopReason, y.Error)
	}
	if tn, mn := h.ex.RunLimits(true); tn != 300 || mn != 180 {
		t.Errorf("work limits %d %d", tn, mn)
	}
	if tn, mn := h.ex.RunLimits(false); tn != 20 || mn != int((h.ex.cfg.RunMax+time.Minute-1)/time.Minute) {
		t.Errorf("read limits %d %d", tn, mn)
	}
}

// A job's own limits only ever lower a run's (RUN-LIMITS, #2773).
func TestCapForTakesTheLowerOfTheSessionsAndTheJobs(t *testing.T) {
	for _, tc := range []struct {
		runMax time.Duration
		job    int
		want   time.Duration
	}{{3 * time.Hour, 0, 3 * time.Hour}, {3 * time.Hour, 30, 30 * time.Minute}, {15 * time.Minute, 30, 15 * time.Minute}, {15 * time.Minute, 15, 15 * time.Minute}} {
		if got := capFor(tc.runMax, tc.job); got != tc.want {
			t.Errorf("capFor(%v, %d) = %v, want %v", tc.runMax, tc.job, got, tc.want)
		}
	}
}

func TestAJobsTurnsLowerTheArgvNeverRaiseIt(t *testing.T) {
	for _, tc := range []struct {
		job  int
		want string
	}{{0, "300"}, {40, "40"}, {900, "300"}} {
		h, _, w := wsHarness(t, nil)
		fakeRights(h, "work")
		dir, _ := w.wsSession(t, "sub", rootUUID)
		x, _, err := h.ex.Send(context.Background(), Request{Session: "claudecode:" + rootUUID, Prompt: "go", Key: "key-job-turns-" + tc.want + strconv.Itoa(tc.job), MaxTurns: tc.job})
		if err != nil {
			t.Fatal(err)
		}
		c := h.sp.child(t, dir)
		c.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
		c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
		c.finish(Exit{Code: 0})
		h.wait(x.ID)
		h.sp.mu.Lock()
		spec := h.sp.specs[0]
		h.sp.mu.Unlock()
		if got := argAfter(spec.Argv, "--max-turns"); got != tc.want {
			t.Errorf("job %d: --max-turns %q, want %s", tc.job, got, tc.want)
		}
	}
}

func TestTheSameKeyWithOtherJobLimitsIsAConflict(t *testing.T) {
	h := newHarness(t, nil)
	x, _, err := h.ex.Send(context.Background(), Request{Session: h.sessions[0].ID, Prompt: "p", Key: "key-job-conflict-1", MaxTurns: 5})
	if err != nil {
		t.Fatal(err)
	}
	if _, replay, err := h.ex.Send(context.Background(), Request{Session: h.sessions[0].ID, Prompt: "p", Key: "key-job-conflict-1", MaxTurns: 5}); err != nil || !replay {
		t.Errorf("the same request: replay %v err %v", replay, err)
	}
	if _, _, err := h.ex.Send(context.Background(), Request{Session: h.sessions[0].ID, Prompt: "p", Key: "key-job-conflict-1", MaxTurns: 6}); err == nil {
		t.Error("the same key with other limits was accepted")
	}
	_ = x
}

func TestTheWallClockTimerOfARunUsesTheJobsMinutes(t *testing.T) {
	src, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(src), "capFor(runMax, r.jobMinutes)"); n != 2 {
		t.Errorf("capFor(runMax, r.jobMinutes) is used %d times in run.go, want 2 (the timer and the limit sentence)", n)
	}
}
