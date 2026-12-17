package claudewire

import (
	"context"
	"testing"
)

// ADR-037 S2: the production Harness answers the console's single-writer question. Without the ADR-035 worker profile (the two-user mode, or single-user
// without worker_roots) there is no scan, and the answer is "unknown": a host that cannot scan never reports that nobody holds a session.
func TestHarnessWithoutAWorkerProfileNeverAnswersNone(t *testing.T) {
	e := newEnv(t)
	h := e.open(t)
	var _ interface {
		HolderState(ctx context.Context, dir string) string
	} = h
	if got := h.HolderState(context.Background(), e.root(t)); got != "unknown" {
		t.Fatalf("no worker profile: %q, want unknown", got)
	}
}
