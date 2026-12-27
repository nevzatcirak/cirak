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
		return nil // the daemon's word: there is nothing to stop
	}
	busyErr := &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
	if b, _ := m.busy(ctx, id); b {
		_ = m.line(ctx, PhaseRefused, Line{Transition: "stop", Outcome: "refused", Reason: "busy", Workspace: id})
		return busyErr
	}
	raced := false
	ok, err := m.transition(ctx, id, "stop", reason, func() (string, int, int64) {
		if b, _ := m.busy(ctx, id); b {
			raced = true
			return "became_busy", 0, 0
		}
		if err := m.d.Controls.Stop(ctx, id); err != nil {
			return "stop_failed", 0, 0
		}
		return "", 0, 0
	})
	switch {
	case raced:
		return busyErr
	case err != nil || !ok:
		return unavailable()
	}
	return nil
}

// Stopped reports whether the daemon says the workspace is stopped, without the workspace's lock and without any change: one read of the daemon's status. It is for a caller that must
// not wait (START-23-2: the preflight of a message to a workspace); an answer it cannot get is not "stopped".
func (m *Manager) Stopped(ctx context.Context, id workspace.ID) bool {
	st, err := m.d.Controls.Status(ctx, id)
	return err == nil && st == workspace.StatusStopped
}
