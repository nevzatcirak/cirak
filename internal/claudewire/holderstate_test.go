package claudewire

import (
	"context"
	"testing"
)

// ADR-037 S2: the production Harness answers the console's single-writer question. The two-user mode has no scan (D74 enables one in single_user only,
// holderstate_su_test.go), and the answer is "unknown": a host that cannot scan never reports that nobody holds a session.
func TestTwoUserHarnessNeverAnswersNone(t *testing.T) {
	e := newEnv(t)
	h := e.open(t)
	var _ interface {
		HolderState(ctx context.Context, uuid, dir string) (string, []int)
	} = h
	if got, pids := h.HolderState(context.Background(), uuid1, e.root(t)); got != "unknown" || pids != nil {
		t.Fatalf("no worker profile: %q, want unknown", got)
	}
}
