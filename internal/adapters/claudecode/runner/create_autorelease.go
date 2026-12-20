package runner

import (
	"context"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Task #1284: a create bootstrap that init verification refused leaves its session guard held (an unknown verdict keeps it, ADR-021 D14 Q3), and the operator had to run
// `cirak admin release-guard` by hand before every upgrade or restart. For a CREATE run only that holds nothing worth holding: Cirak drew the session id itself
// (ADR-035 2.2 item 1), nobody else can hold or resume it, the child is latched at system/init before any model turn, and the key is used and the session never admitted.
// The release is the operator's own (ReleaseGuard: the live check that the child exited and its process group is empty, a settle window, a re-check, then the commit),
// run by the executor once the child has ended. When the check fails the guard stays, exactly as before. A run on an existing session (send_prompt) is never touched.

// createRefusalReleasable is the rule: the verdict is decided by init verification (row 0) and is one of the refusals that row gives: unknown for a wrong identity
// (including a pre-init hook event) or an unapproved extension set, or (D89 item 1.2) the definite failure for the extension set alone, whose guard the verdict did
// not release (claudecode.Config.ReleaseRefusalByCheck) so that this release, with its live check and its audit line, frees it. Every other verdict keeps its guard.
func createRefusalReleasable(v claudecode.Verdict) bool {
	if !v.Decided || v.Row != "0" {
		return false
	}
	switch v.State {
	case "unknown":
		return v.Reason == "IDENTITY_MISMATCH" || v.Reason == "EXTENSIONS_UNAPPROVED"
	case "failed":
		return v.Reason == "EXTENSIONS_UNAPPROVED" && !v.GuardReleased
	}
	return false
}

// guardRecoverableLocked says whether a held guard of this run is one the release check may free: an unknown verdict (ADR-020), or the failed create refusal above.
// The caller holds r.mu.
func (r *run) guardRecoverableLocked() bool {
	return r.view.State == "unknown" || (r.create && r.view.State == "failed" && createRefusalReleasable(r.verdict))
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
		if e.cfg.OnCreateRelease != nil {
			e.cfg.OnCreateRelease(r.session, r.id, ev, err)
		}
	}()
}
