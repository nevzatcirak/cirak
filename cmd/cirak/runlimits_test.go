package main

import (
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"os"
	"strings"
	"testing"
	"time"
)

// RUN-LIMITS (#2773, D224 (1)): which limits govern a run that works in a workspace's container.
func TestContainerWorkLimits(t *testing.T) {
	h := time.Hour
	for _, tc := range []struct {
		name  string
		ownT  int
		ownR  time.Duration
		wT    int
		wR    time.Duration
		wB    string
		wantT int
		wantR time.Duration
		wantB string
	}{
		{"nothing set: the worker's defaults", 0, 0, 0, 0, "", 300, 3 * h, ""},
		{"the maintainer's 200 turns and 2 h are raised, not kept", 200, 2 * h, 0, 0, "", 300, 3 * h, ""},
		{"an own 500 turns and 5 h are never lowered", 500, 5 * h, 0, 0, "", 500, 5 * h, ""},
		{"an own worker value is the rule, even below the default", 500, 5 * h, 40, 30 * time.Minute, "3", 40, 30 * time.Minute, "3"},
		{"a worker value above the host's", 20, 15 * time.Minute, 900, 8 * h, "", 900, 8 * h, ""},
	} {
		turns, run, budget := containerWorkLimits(tc.ownT, tc.ownR, tc.wT, tc.wR, tc.wB)
		if turns != tc.wantT || run != tc.wantR || budget != tc.wantB {
			t.Errorf("%s: got %d %v %q, want %d %v %q", tc.name, turns, run, budget, tc.wantT, tc.wantR, tc.wantB)
		}
	}
}

func TestTheWorkLimitKeysStandWithoutWorkerRootsAndTheOthersDoNot(t *testing.T) {
	for _, k := range []string{"CIRAK_CLAUDE_WORKER_MAX_TURNS", "CIRAK_CLAUDE_WORKER_RUN_MAX", "CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD"} {
		env := func(n string) string {
			if n == k {
				return map[string]string{"CIRAK_CLAUDE_WORKER_MAX_TURNS": "400", "CIRAK_CLAUDE_WORKER_RUN_MAX": "4h", "CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD": "5"}[k]
			}
			return ""
		}
		if wc, err := claudeWorkerConfig(env, nil, "/home/u", 1000, nil, nil); err != nil || wc != nil {
			t.Errorf("%s without worker_roots: %v %v", k, wc, err)
		}
	}
	env := func(n string) string {
		if n == "CIRAK_CLAUDE_WORKER_MIN_FREE" || n == "CIRAK_CLAUDE_WORKER_EGRESS" {
			return "1"
		}
		return ""
	}
	if _, err := claudeWorkerConfig(env, nil, "/home/u", 1000, nil, nil); err == nil || !strings.Contains(err.Error(), "worker_roots") {
		t.Errorf("a worker-only key without worker_roots: %v", err)
	}
}

func TestRemovingTheLastWorkerRootKeepsTheLimitsOfARunThatWorks(t *testing.T) {
	doc := `{"harness":{"claude":{"worker_roots":["/srv/w/ab"],"worker_egress":"x.example"}},"limits":{"claude_worker_max_turns":400,"claude_worker_run_max":"4h","claude_worker_max_budget_usd":"5","claude_worker_min_free":1000}}`
	out, notes, err := removeWorkerRoot([]byte(doc), "ab")
	if err != nil || out == nil {
		t.Fatalf("%v %v", out, err)
	}
	got := string(out)
	for _, keep := range []string{"claude_worker_max_turns", "claude_worker_run_max", "claude_worker_max_budget_usd"} {
		if !strings.Contains(got, keep) {
			t.Errorf("the removal dropped %s: %s", keep, got)
		}
	}
	for _, gone := range []string{"worker_roots", "worker_egress", "claude_worker_min_free"} {
		if strings.Contains(got, gone) {
			t.Errorf("the removal kept %s: %s", gone, got)
		}
	}
	_ = notes
}

func TestTheExecutorConfigGetsTheWorkLimitsOfTheHostAndTheWorkerKeys(t *testing.T) {
	var rc runner.Config
	env := func(k string) string { return map[string]string{"CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD": "4"}[k] }
	if err := setWorkLimits(&rc, env, 500, 5*time.Hour); err != nil {
		t.Fatal(err)
	}
	if rc.WorkMaxTurns != 500 || rc.WorkRunMax != 5*time.Hour || rc.WorkMaxBudgetUSD != "4" {
		t.Errorf("%d %v %q", rc.WorkMaxTurns, rc.WorkRunMax, rc.WorkMaxBudgetUSD)
	}
	if err := setWorkLimits(&rc, func(k string) string { return map[string]string{"CIRAK_CLAUDE_WORKER_MAX_TURNS": "0"}[k] }, 0, 0); err == nil {
		t.Error("a worker limit outside its bounds is refused")
	}
}

func TestTheSingleUserStartGivesTheExecutorTheWorkLimits(t *testing.T) {
	src, err := os.ReadFile("claude.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "setWorkLimits(&cfg.Runner, env, turns, runMax)") {
		t.Error("the single_user start does not call setWorkLimits: a run that works would keep the read-only limits")
	}
}
