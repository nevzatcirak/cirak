package runner

import (
	"context"
	"log/slog"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// Task #1284: a create bootstrap that init verification refused leaves its session guard held (an unknown verdict keeps it, ADR-021 D14 Q3), and the operator had to run
// `cirak admin release-guard` by hand before every upgrade or restart. For a CREATE run only that holds nothing worth holding: Cirak drew the session id itself
// (ADR-035 2.2 item 1), nobody else can hold or resume it, the child is latched at system/init before any model turn, and the key is used and the session never admitted.
// The release is the operator's own (ReleaseGuard: the live check that the child exited and its process group is empty, a settle window, a re-check, then the commit),
// run by the executor once the child has ended. When the check fails the guard stays, exactly as before. A run on an existing session (send_prompt) is never touched.

// createRefusalReleasable is the rule: the verdict is decided, unknown, latched by init verification (row 0), and its reason is one of the two refusals that row gives
// (a wrong identity, including a pre-init hook event, or an unapproved extension set). Every other unknown verdict keeps its guard.
func createRefusalReleasable(v claudecode.Verdict) bool {
	return v.Decided && v.State == "unknown" && v.Row == "0" && (v.Reason == "IDENTITY_MISMATCH" || v.Reason == "EXTENSIONS_UNAPPROVED")
}

// autoReleaseCreate starts the release of a refused create's guard. It is called at the end of work, while the run still holds a slot of the executor's wait group, and
// returns at once: the release waits for the run to be done, then for the settle window, off the caller's path.
func (e *Executor) autoReleaseCreate(r *run, v claudecode.Verdict) {
	if !r.create || !createRefusalReleasable(v) {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		<-r.done
		settle := e.cfg.CreateReleaseSettle
		if settle <= 0 {
			settle = DefaultReleaseSettle
		}
		ctx, cancel := context.WithTimeout(context.Background(), settle+30*time.Second)
		defer cancel()
		ev, err := e.ReleaseGuard(ctx, r.session, r.id, ReleaseOptions{Settle: settle})
		attrs := []any{"event", "guard_release", "tool", "create", "harness", "claudecode", "session_id", r.session, "execution_id", r.id}
		if err == nil {
			attrs = append(attrs, "outcome", "released", "accepted", true, "guard_released_by", "create_init_refusal")
		} else {
			code := "INTERNAL"
			if ee, ok := err.(*execution.Error); ok {
				code = ee.Code
			}
			attrs = append(attrs, "outcome", "refused", "accepted", false, "error_code", code)
		}
		if ev.Harness != "" {
			attrs = append(attrs, "child_exited", ev.ChildExited, "group_empty", ev.GroupEmpty, "rechecked", ev.Rechecked)
			if ev.Row != "" {
				attrs = append(attrs, "row", ev.Row)
			}
			if ev.ExitClass != "" {
				attrs = append(attrs, "exit_class", ev.ExitClass)
			}
			if ev.SettleMS > 0 {
				attrs = append(attrs, "settle_ms", ev.SettleMS)
			}
		}
		slog.Default().Info("guard release", attrs...)
	}()
}
