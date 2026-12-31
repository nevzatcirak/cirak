package execution

import (
	"context"
	"time"
)

// ADR-034 S1 (D53): wait_execution, a bounded, read-only long-poll over the in-memory execution record.
//
// The wait takes snapshots of the run view and sleeps on a per-run wake channel that setViewLocked closes on EVERY view change, so there is
// no polling loop, no ticker, no native read and no manager or run lock held while waiting. It never changes state, never holds the session
// guard and never blocks Send or Interrupt.
const (
	// MaxWait is the longest wait one call may hold: the Bridge's own HTTP server writes with a 30 s WriteTimeout, so 25 s leaves a 5 s margin
	// (ADR-034 section 2). It caps the caller's request; a larger value is clamped, never trusted.
	MaxWait = 25 * time.Second
	// MaxWaits is the number of waits one Manager serves at once (the server is single-principal, so the cap is per server).
	MaxWaits = 4
)

// Wait reasons and attention kinds (a closed set).
const (
	WaitTerminal  = "terminal"
	WaitAttention = "attention"
	WaitTimeout   = "timeout"

	AttentionPermission = "permission"
	AttentionStall      = "stall"
	AttentionUnresolved = "unresolved"
	AttentionUnknown    = "unknown"
	// AttentionToolLong is the remark of a tool that has run past tool_long_s (#2776): not a stall, said ONCE per tool (its start), never again for the same tool.
	AttentionToolLong = "tool_long"
	// ADR-034 names a "question" kind for the answerable questions of ADR-024 A2 (D47). That path is not implemented, so no run can report it yet;
	// when it lands, attentionOf gains one branch and this closed set one value.
)

// WaitInfo is the wait block of a wait_execution response: why the call returned, which attention kind (attention only) and how long it waited.
type WaitInfo struct {
	Reason    string `json:"reason"`
	Attention string `json:"attention,omitempty"`
	WaitedMS  int64  `json:"waited_ms"`
}

// setViewLocked is the ONE funnel through which every write to a run's Execution view passes (a static test asserts that no other site
// assigns it). Caller holds x.mu. After f has run it closes the run's wake channel, if a wait created one, so every waiter re-reads the view;
// a run nobody waits on pays nothing (the channel is created only by a waiter).
func (x *run) setViewLocked(f func(v *Execution)) {
	f(&x.view)
	x.emitLocked()
	if x.wake != nil {
		close(x.wake)
		x.wake = nil
	}
}

// attentionOf reports the closed attention kind a snapshot needs from the operator, or "". It is LEVEL-triggered: a standing permission, a
// standing stall, an unresolved or unknown run stays true until the caller acts or the run changes. stall_suspected is report-only (ADR-017)
// and only wakes the caller; it never changes the state.
func attentionOf(v Execution) string {
	switch {
	case v.State == "waiting_for_permission" || (v.PendingPermissionCount != nil && *v.PendingPermissionCount > 0):
		return AttentionPermission
	case v.Unresolved != nil:
		return AttentionUnresolved
	case v.State == "unknown":
		return AttentionUnknown
	case v.Liveness != nil && v.Liveness.StallSuspected:
		return AttentionStall
	}
	return ""
}

// attentionLocked is attentionOf plus the one-time tool remark. Caller holds x.mu. The remark is not level-triggered: it is spent when it is said, so a caller
// that loops on wait_execution is not woken again by the same long tool.
func (x *run) attentionLocked(v Execution) string {
	if a := attentionOf(v); a != "" {
		return a
	}
	if l := v.Liveness; l != nil && l.Explanation == explanationToolRunningLong && l.Tool != nil && !l.Tool.RunningSince.Equal(x.toolLongSaid) {
		x.toolLongSaid = l.Tool.RunningSince
		return AttentionToolLong
	}
	return ""
}

// IsTerminal reports whether a state is a final one; AttentionOf is attentionOf for a caller outside the package (the claudecode: wait of the MCP layer, CHAT-TRUTH #2750).
func IsTerminal(state string) bool { return terminal(state) }

// AttentionOf is the closed attention kind a snapshot needs from the operator, or "".
func AttentionOf(v Execution) string { return attentionOf(v) }

// WaitExecution waits up to timeout (clamped to MaxWait; a value at or below zero returns the current snapshot at once) for the execution to
// reach a terminal state (until == WaitTerminal) or to need attention as well (until == WaitAttention), and returns the snapshot and why it
// returned. A terminal state returns at once with reason terminal; the timeout returns the current snapshot with reason timeout, never a
// fabricated completion. It reads only the in-memory record (no native call): the monitor already updates it. At most MaxWaits waits run per
// Manager and one per execution; an extra wait is refused with BUSY_WAIT and changes nothing.
func (m *Manager) WaitExecution(ctx context.Context, id, until string, timeout time.Duration) (Execution, WaitInfo, error) {
	start := time.Now()
	if until != WaitTerminal && until != WaitAttention {
		return Execution{}, WaitInfo{}, Fail("INVALID_INPUT", "until must be terminal or attention")
	}
	if err := ctx.Err(); err != nil {
		return Execution{}, WaitInfo{}, err
	}
	timeout = clampWait(timeout)
	x, err := m.find(id)
	if err != nil {
		return Execution{}, WaitInfo{}, err
	}
	// One wait per execution, then the per-Manager cap. A refused wait takes nothing.
	x.mu.Lock()
	if x.waiting {
		x.mu.Unlock()
		return Execution{}, WaitInfo{}, &Error{Code: "BUSY_WAIT", Message: "a wait on this execution is already in flight; retry after it returns", Retryable: true, ExecutionID: id}
	}
	if m.waits.Add(1) > MaxWaits {
		m.waits.Add(-1)
		x.mu.Unlock()
		return Execution{}, WaitInfo{}, &Error{Code: "BUSY_WAIT", Message: "too many waits are in flight; retry after one returns", Retryable: true}
	}
	x.waiting = true
	x.mu.Unlock()
	defer func() {
		x.mu.Lock()
		x.waiting = false
		x.mu.Unlock()
		m.waits.Add(-1)
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	info := func(reason, attention string) WaitInfo {
		return WaitInfo{Reason: reason, Attention: attention, WaitedMS: time.Since(start).Milliseconds()}
	}
	for {
		m.waitLoops.Add(1)
		x.mu.Lock()
		v := snapshot(x.view)
		if terminal(v.State) {
			x.mu.Unlock()
			return v, info(WaitTerminal, ""), nil
		}
		// A closing Manager wins over everything but a terminal answer (B N-P2): Close cancels m.ctx BEFORE the monitor writes its final view, so a waiter that
		// saw that view also sees the cancellation here, and the outcome no longer depends on which channel the select below happened to pick.
		if m.ctx.Err() != nil {
			x.mu.Unlock()
			return Execution{}, WaitInfo{}, closedWait(id)
		}
		// A run whose monitor has ended and that is not terminal is never written again by the monitor (a refresh from another call may), so waiting for
		// terminal on it would hold one of the slots for the whole timeout: it returns at once with its attention reason, whatever until says (B P3-1).
		if until == WaitAttention || x.monitorDone {
			if a := x.attentionLocked(v); a != "" {
				x.mu.Unlock()
				return v, info(WaitAttention, a), nil
			}
		}
		if timeout <= 0 {
			x.mu.Unlock()
			return v, info(WaitTimeout, ""), nil
		}
		if x.wake == nil {
			x.wake = make(chan struct{})
		}
		wake := x.wake
		x.mu.Unlock()
		select {
		case <-wake:
		case <-timer.C:
			x.mu.Lock()
			v = snapshot(x.view)
			a := ""
			if until == WaitAttention && !terminal(v.State) {
				a = x.attentionLocked(v)
			}
			x.mu.Unlock()
			// A view change that landed together with the deadline still counts.
			if terminal(v.State) {
				return v, info(WaitTerminal, ""), nil
			}
			if a != "" {
				return v, info(WaitAttention, a), nil
			}
			return v, info(WaitTimeout, ""), nil
		case <-ctx.Done():
			return Execution{}, WaitInfo{}, ctx.Err()
		case <-m.ctx.Done():
			return Execution{}, WaitInfo{}, closedWait(id)
		}
	}
}

// clampWait bounds a requested wait to MaxWait; a negative value is zero (the current snapshot, no waiting).
func clampWait(d time.Duration) time.Duration {
	if d > MaxWait {
		return MaxWait
	}
	if d < 0 {
		return 0
	}
	return d
}

// waitsInFlight reports the number of waits in flight (tests).
func (m *Manager) waitsInFlight() int { return int(m.waits.Load()) }

// closedWait is the answer of a wait on a Manager that is closing: a wait is a read, not an uncertain mutation, so a retryable upstream word, never
// UNKNOWN_OUTCOME (C P3-4a).
func closedWait(id string) error {
	return &Error{Code: "UPSTREAM_FAILURE", Message: "the Bridge is shutting down; retry the wait after it restarts", Retryable: true, ExecutionID: id}
}
