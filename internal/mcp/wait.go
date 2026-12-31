package mcp

import (
	"context"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
)

// waitExecutionDescription is the wait_execution tool text (ADR-034 S1). It carries the level-triggered rule and the bounds the schema also states.
const waitExecutionDescription = "Wait up to timeout_s (1 to 25, default 25) for an OpenCode execution to finish or to need attention, then return its status object and why it returned " +
	"(wait.reason terminal, attention or timeout); never messages or output text. until=attention (default) also returns for a pending permission, a stall suspicion or an " +
	"unresolved or unknown outcome, and once for a tool that has run past tool_long_s (wait.attention tool_long: a remark, not a stall; a tool that runs is working); until=terminal waits for completed, failed or interrupted only, except that a run whose monitor has ended and that is not terminal returns at once with its attention reason, because nothing will change it. Attention is level-triggered: while the condition stands, the next call returns at once, " +
	"so act on it (or switch to until=terminal) instead of looping. A timeout is not completion. Read-only: it starts nothing and changes nothing; at most 4 waits run at once for each harness (OpenCode and Claude Code count apart) and 1 per " +
	"execution (BUSY_WAIT, retryable). The same contract holds for claudecode: executions: the call returns the moment the run ends, with no polling; a stall or an unresolved outcome of such a run is seen when the call starts and when it times out."

// writeDeadlineMargin is what the HTTP write deadline keeps beyond the longest wait; writeDeadlineAfterBody is the deadline ServeHTTP sets from the
// moment the request body has been read (ADR-034 S1).
const (
	writeDeadlineMargin    = 5 * time.Second
	writeDeadlineAfterBody = execution.MaxWait + writeDeadlineMargin
)

// writeWindow is the time a response has after the body was read.
func (s *Server) writeWindow() time.Duration {
	if s.writeAfterBody > 0 {
		return s.writeAfterBody
	}
	return writeDeadlineAfterBody
}

// waitExecution is the wait_execution tool (ADR-034 S1): the same per-session authorization as get_execution_status, BEFORE any wait, then
// Manager.WaitExecution. The budget is counted from the entry of this call, which is after the body was read, and ServeHTTP moves the write deadline to
// that moment plus the maximum wait and the margin, so neither a late body nor the authorization before the wait can cut the response (B P2-1, N-P1).
func (s *Server) waitExecution(ctx context.Context, a args) (any, error) {
	start := time.Now()
	if s.Claude != nil && s.Claude.Owns(a.ExecutionID) {
		return s.claudeWait(ctx, a, start)
	}
	x, e := s.Runs.Snapshot(ctx, a.ExecutionID)
	if e != nil {
		// RUN-RECORD (FIX-2841 P3-3): a run the memory does not hold is told as status and result tell it; one that is in the record is not live, so there is nothing to wait for
		var ee *execution.Error
		if errors.As(e, &ee) && ee.Code == "NOT_FOUND" && s.Claude != nil {
			lk := s.recordedExecution(ctx, a.ExecutionID)
			if lk.found {
				if _, e := s.claudeSession(ctx, lk.x.SessionID); e != nil {
					return nil, e
				}
				return nil, execution.Fail("NOT_FOUND", recordMessageWait)
			}
			return nil, recordGone(lk)
		}
		return nil, e
	}
	id, e := native(x.SessionID)
	if e != nil {
		return nil, e
	}
	meta, _, e := s.authorized(ctx, id)
	if e != nil {
		return nil, e
	}
	if e = s.Runs.ValidateSession(ctx, a.ExecutionID, meta); e != nil {
		return nil, e
	}
	v, info, e := s.Runs.WaitExecution(ctx, a.ExecutionID, waitUntil(a.Until), waitBudget(start, a.TimeoutS, time.Now()))
	if e != nil {
		return nil, e
	}
	return WaitOutput{Execution: v, Wait: info}, nil
}

// waitUntil is the until value of a call: attention by default.
func waitUntil(until string) string {
	if until == "" {
		return execution.WaitAttention
	}
	return until
}

// waitBudget is the time left for the wait: timeout_s (25 by default) counted from the start of the call, so the authorization work done before the wait is
// spent from the same budget (ServeHTTP moved the write deadline to cover the maximum wait after the body was read). It never goes below zero.
func waitBudget(start time.Time, timeoutS int, now time.Time) time.Duration {
	timeout := time.Duration(maxWaitSeconds) * time.Second
	if timeoutS > 0 {
		timeout = time.Duration(timeoutS) * time.Second
	}
	if left := timeout - now.Sub(start); left > 0 {
		return left
	}
	return 0
}

// ClaudeWaiter is the optional seam of a Claude Code adapter that can say when a run has ended (claudewire.Harness): Wait returns the final snapshot once the child
// was reaped, or ctx's error.
type ClaudeWaiter interface {
	Wait(ctx context.Context, executionID string) (execution.Execution, error)
}

// claudeWait is wait_execution for a claudecode: execution (CHAT-TRUTH #2750): the same authorization as get_execution_status BEFORE any wait, the same bounds
// (timeout_s 1 to 25 counted from the call's entry), until, level-triggered answer and BUSY_WAIT (one wait per execution, MaxWaits at once). The state comes from the
// run's own end (Wait), not from reading the transcript.
func (s *Server) claudeWait(ctx context.Context, a args, start time.Time) (any, error) {
	until := waitUntil(a.Until)
	if until != execution.WaitTerminal && until != execution.WaitAttention {
		return nil, execution.Fail("INVALID_INPUT", "until must be terminal or attention")
	}
	w, ok := s.Claude.(ClaudeWaiter)
	if !ok {
		return nil, execution.Fail("INVALID_INPUT", "wait_execution is not available for claudecode: executions")
	}
	x, e := s.Claude.Get(a.ExecutionID)
	if e != nil {
		return nil, e
	}
	if _, e = s.claudeSession(ctx, x.SessionID); e != nil {
		return nil, e
	}
	if e = s.claudeWaitSlot(a.ExecutionID); e != nil {
		return nil, e
	}
	defer s.claudeWaitFree(a.ExecutionID)
	info := func(reason, attention string) execution.WaitInfo {
		return execution.WaitInfo{Reason: reason, Attention: attention, WaitedMS: time.Since(start).Milliseconds()}
	}
	decide := func(v execution.Execution, timedOut bool) (WaitOutput, bool) {
		if execution.IsTerminal(v.State) {
			return WaitOutput{Execution: v, Wait: info(execution.WaitTerminal, "")}, true
		}
		if until == execution.WaitAttention {
			if at := execution.AttentionOf(v); at != "" {
				return WaitOutput{Execution: v, Wait: info(execution.WaitAttention, at)}, true
			}
		}
		if timedOut {
			return WaitOutput{Execution: v, Wait: info(execution.WaitTimeout, "")}, true
		}
		return WaitOutput{}, false
	}
	budget := waitBudget(start, a.TimeoutS, time.Now())
	if out, done := decide(x, budget <= 0); done {
		return out, nil
	}
	wctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	v, err := w.Wait(wctx, a.ExecutionID)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil { // the budget ended first: the snapshot Wait returned is the run's state now
		v, e = s.Claude.Get(a.ExecutionID)
		if e != nil {
			return nil, e
		}
	}
	out, _ := decide(v, true)
	return out, nil
}

// claudeWaitSlot takes the one wait of an execution and one of the MaxWaits places (BUSY_WAIT, retryable, when either is taken).
func (s *Server) claudeWaitSlot(id string) error {
	s.claudeWaitMu.Lock()
	defer s.claudeWaitMu.Unlock()
	if s.claudeWaits[id] {
		return &execution.Error{Code: "BUSY_WAIT", Message: "a wait on this execution is already in flight; retry after it returns", Retryable: true, ExecutionID: id}
	}
	if len(s.claudeWaits) >= execution.MaxWaits {
		return &execution.Error{Code: "BUSY_WAIT", Message: "too many waits are in flight; retry after one returns", Retryable: true}
	}
	if s.claudeWaits == nil {
		s.claudeWaits = map[string]bool{}
	}
	s.claudeWaits[id] = true
	return nil
}

func (s *Server) claudeWaitFree(id string) {
	s.claudeWaitMu.Lock()
	delete(s.claudeWaits, id)
	s.claudeWaitMu.Unlock()
}
