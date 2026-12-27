package wslife

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// StartNow is the console's Start (ADR-038 A6 TF1a): the autostart of a prompt without the prompt. A stopped workspace is started under the same start cap, health check and audit lines
// (reason operator_start); a running one is left alone unless the record or an earlier failed check calls it into question; a dormant one is FORBIDDEN workspace_dormant.
func (m *Manager) StartNow(ctx context.Context, id workspace.ID) error {
	defer m.lock(id)()
	return m.ensureRunning(ctx, id, "operator_start")
}

// StopNow is the console's Stop (D112 A6 DQ-3 (a)): the idle stop without the idle time and with the same evidence. A workspace with an execution, a guard, an attached human or evidence
// that cannot be read is not stopped: FORBIDDEN workspace_busy and one refused line. A workspace that is not running is left alone.
func (m *Manager) StopNow(ctx context.Context, id workspace.ID) error {
	defer m.lock(id)()
	return m.stopLocked(ctx, id, "operator_stop")
}

// stopLocked is StopNow's body for a caller that holds the workspace's lock (the removal): the same evidence, the same refusals, the audit reason of the caller.
func (m *Manager) stopLocked(ctx context.Context, id workspace.ID, reason string) error {
	return m.stop(ctx, id, reason, false)
}

// StopAnyway is the console's "Stop anyway" (STOP-BTN, task #2123): the same stop, but for a workspace that StopNow refused only because what is NOT the Bridge's own cannot be trusted:
// attached "humans" (the exec instances the runner did not start, which include the main process an older release's agent counts) or an exec list the daemon cannot give. A run of the
// Bridge's own (an execution running, submitting, waiting for approval or of unknown end, a held guard) is never stopped by it, nor is a workspace the Bridge's own evidence cannot be read
// for: FORBIDDEN workspace_in_use. Its audit reason is operator_stop_anyway.
func (m *Manager) StopAnyway(ctx context.Context, id workspace.ID) error {
	defer m.lock(id)()
	return m.stop(ctx, id, "operator_stop_anyway", true)
}

// holds says whether the stop must be refused: for the plain stop anything Cirak's evidence says (busy); for Stop anyway only the Bridge's own runs and guards, or no evidence of them.
func (m *Manager) holds(ctx context.Context, id workspace.ID, force bool) bool {
	if !force {
		b, _ := m.busy(ctx, id)
		return b
	}
	if m.d.Evidence == nil {
		return true
	}
	a, err := m.d.Evidence.Activity(ctx, id)
	return err != nil || a.Running > 0 || a.Submitting > 0 || a.WaitingForPermission > 0 || a.Unknown > 0 || a.GuardHeld
}

// settleStopped brings a record that says `running` to the daemon's word, `stopped` (a container stopped by hand, by a reboot or by an OOM kill): it no longer counts for the memory of the
// running workspaces, and what a run left in it ended with it. One audited stop transition with the reason daemon_stopped; the caller holds the workspace's lock.
func (m *Manager) settleStopped(ctx context.Context, r workspace.Record) error {
	ok, err := m.transition(ctx, r.ID, "stop", "daemon_stopped", func() (string, int, int64) {
		r.Status, r.UpdatedAt = workspace.StatusStopped, m.d.Now()
		if err := m.d.Records.Put(ctx, r); err != nil {
			return "record_failed", 0, 0
		}
		return "", 0, 0
	})
	if err != nil || !ok {
		return unavailable()
	}
	return nil
}

func (m *Manager) stop(ctx context.Context, id workspace.ID, reason string, force bool) error {
	r, err := m.d.Records.Get(ctx, id)
	if err != nil {
		return closed(err)
	}
	if r.Status != workspace.StatusRunning {
		return nil
	}
	st, err := m.d.Controls.Status(ctx, id)
	if err != nil {
		return unavailable()
	}
	if st != workspace.StatusRunning {
		return m.settleStopped(ctx, r) // the daemon's word: there is nothing to stop, and the record is brought to it
	}
	word, refused := workspace.ReasonBusy, "busy"
	if force {
		word, refused = workspace.ReasonInUse, "in_use"
	}
	held := &workspace.Error{Code: workspace.CodeForbidden, Reason: word}
	if m.holds(ctx, id, force) {
		_ = m.line(ctx, PhaseRefused, Line{Transition: "stop", Outcome: "refused", Reason: refused, Workspace: id})
		return held
	}
	raced := false
	ok, err := m.transition(ctx, id, "stop", reason, func() (string, int, int64) {
		if m.holds(ctx, id, force) {
			raced = true
			return "became_busy", 0, 0 // the evidence is read again after the intent line, just before the stop
		}
		if err := m.d.Controls.Stop(ctx, id); err != nil {
			return "stop_failed", 0, 0
		}
		return "", 0, 0
	})
	switch {
	case raced:
		return held
	case err != nil || !ok:
		return unavailable()
	}
	return nil
}
