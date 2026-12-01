package execution

import (
	"context"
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
