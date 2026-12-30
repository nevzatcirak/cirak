package runner

import (
	"strconv"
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
