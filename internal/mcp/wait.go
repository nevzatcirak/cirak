package mcp

import (
	"context"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
)

// waitExecutionDescription is the wait_execution tool text (ADR-034 S1). It carries the level-triggered rule and the bounds the schema also states.
const waitExecutionDescription = "Wait up to timeout_s (1 to 25, default 25) for an OpenCode execution to finish or to need attention, then return its status object and why it returned " +
	"(wait.reason terminal, attention or timeout); never messages or output text. until=attention (default) also returns for a pending permission, a stall suspicion or an " +
	"unresolved or unknown outcome, and once for a tool that has run past tool_long_s (wait.attention tool_long: a remark, not a stall; a tool that runs is working); until=terminal waits for completed, failed or interrupted only, except that a run whose monitor has ended and that is not terminal returns at once with its attention reason, because nothing will change it. Attention is level-triggered: while the condition stands, the next call returns at once, " +
	"so act on it (or switch to until=terminal) instead of looping. A timeout is not completion. Read-only: it starts nothing and changes nothing; at most 4 waits run at once and 1 per " +
	"execution (BUSY_WAIT, retryable). Not available for claudecode: executions."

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
		return nil, execution.Fail("INVALID_INPUT", "wait_execution is not available for claudecode: executions")
	}
	x, e := s.Runs.Snapshot(ctx, a.ExecutionID)
	if e != nil {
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
