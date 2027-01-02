package execution

import (
	"context"
	"log/slog"
	"regexp"
	"strconv"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/audit"
)

// ASK-STUCK (#3217): a question of OpenCode that nobody can answer (the permission relay is off, or the request is not verified: ADR-024 A1.1) must not hold a session for ever. Stopping a run
// refuses the questions of ITS session first (reject only, never allow: a refusal grants nothing), each audited as one attempt and one result line of the permission reply's own journal
// (policy_rule stop_rejects_pending), and only then aborts. A session has one run at a time (the guard), so what it has pending belongs to that run or to no run at all.

const (
	policyRuleStopRejects = "stop_rejects_pending"
	maxStopRejects        = 16 // a bound: more than this in one session is not a question a person is waiting to answer
)

// A failed refusal never stops the stop (the person asked for the stop): it is logged and the abort goes on.
var stopExecID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// rejectPendingOfSession refuses the pending native requests of session, for the run executionID, and returns how many were refused (native accepted). It needs the list of pending requests (with ids), a
// way to reply (the installed replier, or the runner when it can reply) and the journal; without the journal nothing is refused (fail closed, as the reply tool is).
func (m *Manager) rejectPendingOfSession(ctx context.Context, r Runner, session, directory, executionID string) int {
	if !opencode.ValidID(session, "ses") || !stopExecID.MatchString(executionID) {
		return 0
	}
	var w AttemptWriter = audit.Default()
	if abox := m.attempts.Load(); abox != nil {
		w = abox.w
	}
	if w.Unavailable() {
		return 0
	}
	var rep PermissionReplier
	if rbox := m.replier.Load(); rbox != nil {
		rep = rbox.r
	} else if rr, ok := r.(PermissionReplier); ok {
		rep = rr
	}
	if rep == nil {
		return 0
	}
	list, err := r.Permissions(ctx)
	if err != nil {
		return 0
	}
	done := 0
	for _, p := range list {
		if p.SessionID != session || !permissionIDPattern.MatchString(p.ID) {
			continue
		}
		if done >= maxStopRejects {
			break
		}
		id, err := newAttemptID()
		if err != nil {
			return done
		}
		f := audit.Fields{"tool": "reply_permission", "attempt": "1", "attempt_id": id, "decision": decisionReject, "permission_id": p.ID, "execution_id": executionID,
			"session_id": "opencode:" + session, "policy_mode": policyModeRejectOnly, "policy_rule": policyRuleStopRejects, "process_start": m.processStart}
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditWriteTimeout)
		werr := w.Write(wctx, f)
		cancel()
		if werr != nil {
			return done // no line, no native write
		}
		rctx, rcancel := m.readContext(ctx)
		rerr := rep.ReplyPermission(rctx, session, directory, p.ID, nativeReplyReject)
		rcancel()
		outcome, accepted := "replied", rerr == nil
		res := audit.Fields{}
		for k, v := range f {
			res[k] = v
		}
		if rerr != nil {
			outcome = "unknown_outcome"
			res["error_code"] = "UNKNOWN_OUTCOME"
			res["reason"] = "stop_reject_failed"
			slog.Warn("stop could not refuse a pending question", "reason", "stop_reject_failed")
		} else {
			done++
		}
		res["outcome"], res["accepted"] = outcome, strconv.FormatBool(accepted)
		wctx2, cancel2 := context.WithTimeout(context.WithoutCancel(ctx), auditWriteTimeout)
		if e := w.WritePhase(wctx2, audit.PhaseResult, res); e != nil {
			slog.Error("stop's permission refusal: result line not written", "audit_error", "write_failed")
		}
		cancel2()
	}
	return done
}

// lastRunOf is the id of the newest run of the session this process knows ("" when none): the run an orphaned question is audited against.
func (m *Manager) lastRunOf(session string) string {
	id, best := "", uint64(0)
	for _, x := range m.sessionRuns(session) {
		x.mu.Lock()
		vid, idx := x.view.ID, x.index
		x.mu.Unlock()
		if idx >= best {
			id, best = vid, idx
		}
	}
	return id
}
