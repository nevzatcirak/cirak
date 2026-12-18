package claudewire

import (
	"errors"
	"log/slog"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// logCreateRelease writes the one AUDIT-01 guard_release line of the automatic release of a create refused at init verification (task #1284). Validated values only (the
// canonical session and execution ids, the child and group facts, a closed error code): no prompt, path, name or init detail. `guard_released_by` is present only when the
// guard was released; a failed live check says outcome=refused and the guard stays.
func logCreateRelease(session, executionID string, ev runner.ReleaseEvidence, err error) {
	attrs := []any{"event", "guard_release", "tool", "create", "harness", "claudecode", "session_id", session, "execution_id", executionID}
	if err == nil {
		attrs = append(attrs, "outcome", "released", "accepted", true, "guard_released_by", "create_init_refusal")
	} else {
		code := "INTERNAL"
		var ee *execution.Error
		if errors.As(err, &ee) {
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
}
