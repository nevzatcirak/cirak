package execution

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// S3 restart-guard source: InFlight is the read-only count of executions a
// restart would lose. Terminal runs are retained for the dashboard but do not
// count; unknown (unresolved) runs do.

func TestInFlightCountsRunningThenCompleted(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	if got := m.InFlight(); got != 0 {
		t.Fatalf("empty manager InFlight = %d", got)
	}
	x, err := m.Send(context.Background(), "ses_test", "prompt", "inflight-key")
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, x.ID, "running")
	if got := m.InFlight(); got != 1 {
		t.Fatalf("running manager InFlight = %d, want 1", got)
	}
	complete(f, x.MessageID, "stop", "")
	waitState(t, m, x.ID, "completed")
	if got := m.InFlight(); got != 0 {
		t.Fatalf("completed manager InFlight = %d, want 0", got)
	}
}

func TestInFlightCountsUnknownButNotTerminal(t *testing.T) {
	m := setup(t, &fake{status: "idle"})
	now := time.Now().UTC()
	for _, c := range []struct {
		id, state string
		want      int
	}{
		{"exec_unknown", "unknown", 1},
		{"exec_completed", "completed", 0},
		{"exec_failed", "failed", 0},
		{"exec_interrupted", "interrupted", 0},
	} {
		x := &run{view: Execution{ID: c.id, SessionID: "opencode:ses_test", State: c.state, Started: now, Updated: now}, native: "ses_test", op: make(chan struct{}, 1)}
		m.mu.Lock()
		m.runs[c.id] = x
		m.mu.Unlock()
		if got := m.InFlight(); got != c.want {
			t.Fatalf("%s: InFlight = %d, want %d", c.state, got, c.want)
		}
		delete(m.runs, c.id)
	}
}

func TestInFlightRunsNamesRunsWordsAndStart(t *testing.T) {
	m := setup(t, &fake{status: "idle"})
	t0 := time.Date(2027, 1, 1, 20, 15, 0, 0, time.UTC)
	add := func(id, state string, started time.Time, tune func(*run)) {
		x := &run{native: "ses_test", op: make(chan struct{}, 1), view: Execution{ID: id, SessionID: "opencode:ses_test", State: state, Started: started, Updated: started}}
		if tune != nil {
			tune(x)
		}
		m.mu.Lock()
		m.runs[id] = x
		m.mu.Unlock()
	}
	add("exec_working", "running", t0, nil)
	add("exec_submitting", "submitting", t0.Add(time.Minute), nil)
	add("exec_no_answer", "unknown", t0.Add(2*time.Minute), func(x *run) {
		x.monitorDone, x.lastLookOK, x.lastIdle, x.lastAlive = true, true, true, false
	})
	add("exec_unknown_not_idle", "unknown", t0.Add(3*time.Minute), func(x *run) {
		x.monitorDone, x.lastLookOK, x.lastIdle, x.lastAlive = true, true, false, true
	})
	add("exec_unknown_monitor", "unknown", t0.Add(4*time.Minute), func(x *run) {
		x.monitorDone, x.lastLookOK, x.lastIdle, x.lastAlive = true, true, true, false
		_ = x
	})
	add("exec_done", "completed", t0.Add(5*time.Minute), nil)
	// the last one is terminal: reset it to completed and fix the unknown one with an open monitor
	m.mu.Lock()
	m.runs["exec_unknown_monitor"].monitorDone = false
	m.mu.Unlock()

	if got := m.InFlight(); got != 5 {
		t.Fatalf("InFlight = %d, want 5", got)
	}
	out := m.InFlightRuns()
	if len(out) != 5 {
		t.Fatalf("InFlightRuns = %+v, want 5 entries", out)
	}
	want := map[string]string{
		"exec_working":          InFlightWorking,
		"exec_submitting":       InFlightWorking,
		"exec_no_answer":        InFlightNoAnswer,
		"exec_unknown_not_idle": InFlightWorking,
		"exec_unknown_monitor":  InFlightWorking,
	}
	for _, r := range out {
		if r.SessionID != "opencode:ses_test" || r.State != want[r.ExecutionID] {
			t.Errorf("run = %+v, want state %q", r, want[r.ExecutionID])
		}
		if r.Started == "" {
			t.Errorf("%s has no start time", r.ExecutionID)
		}
		if _, err := time.Parse(time.RFC3339, r.Started); err != nil {
			t.Errorf("%s start %q: %v", r.ExecutionID, r.Started, err)
		}
	}
}

func TestInFlightRunsAreBoundedToTen(t *testing.T) {
	m := setup(t, &fake{status: "idle"})
	t0 := time.Date(2027, 1, 1, 20, 0, 0, 0, time.UTC)
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("%032x", i+1)
		x := &run{native: "ses_test", op: make(chan struct{}, 1), view: Execution{ID: id, SessionID: "opencode:ses_test", State: "running", Started: t0.Add(time.Duration(i) * time.Second)}}
		m.mu.Lock()
		m.runs[id] = x
		m.mu.Unlock()
	}
	if got := len(m.InFlightRuns()); got != 10 {
		t.Fatalf("InFlightRuns len = %d, want 10", got)
	}
}
