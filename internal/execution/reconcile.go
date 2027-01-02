package execution

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

type directoryScoped interface{ Directory() string }
type reconciliation struct {
	done chan struct{}
	err  error
}

func take(ctx context.Context, gate chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func give(gate chan struct{}) { <-gate }
func copyTime(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func snapshot(v Execution) Execution {
	v.Ended = copyTime(v.Ended)
	v.MonitorEndedAt = copyTime(v.MonitorEndedAt)
	v.MonitorUntil = copyTime(v.MonitorUntil)
	v.ReconciledAt = copyTime(v.ReconciledAt)
	v.GuardReleasedAt = copyTime(v.GuardReleasedAt)
	v.RetryAttemptSince = copyTime(v.RetryAttemptSince)
	v.UnavailableSince = copyTime(v.UnavailableSince)
	if v.LocalFailure != nil {
		local := *v.LocalFailure
		v.LocalFailure = &local
	}
	if v.Unresolved != nil {
		u := *v.Unresolved
		u.LastCheckedAt = copyTime(u.LastCheckedAt)
		v.Unresolved = &u
	}
	v.Liveness = copyLiveness(v.Liveness)
	if v.CostUSDRun != nil {
		c := *v.CostUSDRun
		v.CostUSDRun = &c
	}
	if v.Record != nil {
		r := *v.Record
		r.Missing = append([]string(nil), r.Missing...)
		v.Record = &r
	}
	v.PermissionRejection = copyRejection(v.PermissionRejection)
	// ADR-024 S1: present only while waiting for permission; any other state,
	// including a stale value, reports neither field.
	if v.State == "waiting_for_permission" {
		v.PendingPermission = copyPending(v.PendingPermission)
		v.PendingPermissionCount = copyCount(v.PendingPermissionCount)
	} else {
		v.PendingPermission, v.PendingPermissionCount, v.PendingPermissionNote = nil, nil, ""
	}
	return v
}

// Caller holds run.mu. preserve keeps the cause that stopped background tracking.
func unresolved(x *run, reason, message string, now time.Time, preserve bool) {
	if terminal(x.view.State) {
		return
	}
	old := x.view.Unresolved
	u := &Unresolved{Reason: reason, Since: now}
	if old != nil {
		if preserve || old.Reason == reason {
			u.Reason = old.Reason
			u.Since = old.Since
		}
		u.LastCheckedAt = copyTime(old.LastCheckedAt)
	}
	x.setViewLocked(func(v *Execution) {
		v.Unresolved = u
		v.State = "unknown"
		v.Error = "UNKNOWN_OUTCOME: " + message
		v.Updated = now
	})
}

// validateSession re-checks the accepted workspace identity. Its filesystem
// calls are bounded; errFSTimeout means the check did not complete, which every
// caller maps to its own fail-closed outcome (never a pass, never a mismatch).
func validateSession(ctx context.Context, x *run, meta opencode.Session) error {
	return checkSession(ctx, x, meta, false)
}

// revalidateSession is validateSession for a check that must observe the
// filesystem after a given point (V7, after the native reads): it never joins
// a bounded call that started earlier (R5-PR67-REVIEW P3-1).
func revalidateSession(ctx context.Context, x *run, meta opencode.Session) error {
	return checkSession(ctx, x, meta, true)
}

func checkSession(ctx context.Context, x *run, meta opencode.Session, fresh bool) error {
	if meta.ID != x.native || meta.Directory != x.directory {
		return Fail("FORBIDDEN", "execution session or workspace changed")
	}
	resolve, inspect := evalSymlinks, stat
	if fresh {
		resolve, inspect = evalSymlinksFresh, statFresh
	}
	canonical, err := resolve(ctx, meta.Directory)
	if errors.Is(err, errFSTimeout) {
		return errFSTimeout
	}
	if err != nil || canonical != x.canonicalDirectory || canonical != meta.Directory {
		return Fail("FORBIDDEN", "execution workspace identity changed")
	}
	info, err := inspect(ctx, canonical)
	if errors.Is(err, errFSTimeout) {
		return errFSTimeout
	}
	if err != nil || x.workspace == nil || !os.SameFile(x.workspace, info) {
		return Fail("FORBIDDEN", "execution workspace replaced")
	}
	return nil
}

// ValidateSession binds the already authorized MCP metadata to the acceptance
// snapshot, including terminal cached results. No native I/O occurs here; the
// workspace filesystem re-check is bounded and a check that does not complete
// returns a retryable UPSTREAM_TIMEOUT without exposing the execution.
func (m *Manager) ValidateSession(ctx context.Context, id string, meta opencode.Session) error {
	x, err := m.find(id)
	if err != nil {
		return err
	}
	if err = validateSession(ctx, x, meta); errors.Is(err, errFSTimeout) {
		return fsUnavailable("workspace filesystem check did not complete; execution not exposed")
	}
	return err
}

func (m *Manager) beginRead() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.wg.Add(1)
	return true
}
func (m *Manager) readContext(ctx context.Context) (context.Context, context.CancelFunc) {
	bounded, cancel := context.WithTimeout(ctx, m.reconcileTimeout)
	stop := context.AfterFunc(m.ctx, cancel)
	return bounded, func() { stop(); cancel() }
}

// One caller does one bounded probe. Followers join it, or read the cached
// result during the interval cooldown. No reconciliation worker survives a call.
func (m *Manager) refresh(ctx context.Context, x *run) error {
	// Cached terminal results also belong to the original workspace identity.
	if err := validateSession(ctx, x, opencode.Session{ID: x.native, Directory: x.directory}); err != nil {
		if errors.Is(err, errFSTimeout) {
			return fsUnavailable("workspace filesystem check did not complete; execution not exposed")
		}
		return err
	}
	if !m.beginRead() {
		return nil
	}
	defer m.wg.Done()
	bounded, cancel := m.readContext(ctx)
	defer cancel()
	x.mu.Lock()
	if terminal(x.view.State) || !x.monitorDone {
		x.mu.Unlock()
		return nil
	}
	if f := x.flight; f != nil {
		x.mu.Unlock()
		select {
		case <-f.done:
			return f.err
		case <-bounded.Done():
			return bounded.Err()
		}
	}
	if time.Now().Before(x.nextProbe) {
		err := x.probeError
		x.mu.Unlock()
		return err
	}
	flight := &reconciliation{done: make(chan struct{})}
	x.flight = flight
	x.mu.Unlock()
	err := take(bounded, m.reconcileSlots)
	if err == nil {
		defer give(m.reconcileSlots)
		err = take(bounded, x.op)
		if err == nil {
			err = m.probe(bounded, x, true)
			give(x.op)
		}
	}
	x.mu.Lock()
	x.nextProbe = time.Now().Add(m.interval)
	x.probeError = err
	flight.err = err
	x.flight = nil
	close(flight.done)
	x.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// probe runs only while run.op is held. Native reads are never submission
// retries. Terminal transitions and busy release commit once, under run.mu.
func (m *Manager) probe(ctx context.Context, x *run, reconciling bool) error {
	x.mu.Lock()
	already := terminal(x.view.State) || !x.submissionAttempted
	messageID := x.view.MessageID
	executionID := x.view.ID
	x.mu.Unlock()
	if already {
		return nil
	}
	failed := func(reason, message string, err error) error {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.observationValid = false
		x.noteLookLocked(m.clock().UTC(), false, false, false, nil)
		if !terminal(x.view.State) {
			now := time.Now().UTC()
			unresolved(x, reason, message, now, x.monitorDone)
			if reconciling {
				x.setViewLocked(func(v *Execution) { v.Unresolved.LastCheckedAt = &now })
			}
			m.setLiveness(x, m.nativeFailureLiveness(x, ctx, reason, err))
			// Observation failed: never keep a stale actionable detail or count.
			x.setViewLocked(func(v *Execution) {
				v.PermissionRejection = nil
				v.PendingPermission, v.PendingPermissionCount, v.PendingPermissionNote = nil, nil, ""
			})
		}
		// The error is threaded out for classification only: an
		// OBSERVATION_UNAVAILABLE probe keeps its existing public outcome (the
		// execution's unresolved state), while an identity mismatch still returns
		// its Fail error as before.
		if reason == "OBSERVATION_UNAVAILABLE" {
			return nil
		}
		return err
	}
	meta, err := x.runner.Get(ctx, x.native)
	if err != nil {
		return failed("OBSERVATION_UNAVAILABLE", "native metadata unavailable", err)
	}
	if err = validateSession(ctx, x, meta); err != nil {
		if errors.Is(err, errFSTimeout) {
			// V6: unknown, never a mismatch; no promotion, the guard is kept.
			return failed("OBSERVATION_UNAVAILABLE", "workspace identity check did not complete", err)
		}
		x.mu.Lock()
		x.messages = nil
		x.mu.Unlock()
		return failed("IDENTITY_MISMATCH", "original session/workspace no longer matches", err)
	}
	statuses, err := x.runner.Status(ctx)
	if err != nil {
		return failed("OBSERVATION_UNAVAILABLE", "native status unavailable", err)
	}
	msgs, err := readTurnHistory(ctx, x.runner, x.native, messageID)
	if err != nil {
		x.noteHistoryFailure(executionID, err)
		// OC-UNKNOWN (#3214): native says the run works (busy or retrying) and the run is still watched: one unreadable history is not "unknown". The state stays as it was, the liveness says the look failed.
		if m.keepWhileBusy(ctx, x, statuses, err) {
			return nil
		}
		return failed("OBSERVATION_UNAVAILABLE", "native history unavailable", err)
	}
	permissions, err := x.runner.Permissions(ctx)
	if err != nil {
		return failed("OBSERVATION_UNAVAILABLE", "native permissions unavailable", err)
	}
	// Native reads are not atomic. Detect observed replacement during those reads
	// before exposing content, committing terminal proof or permitting interruption.
	if err = revalidateSession(ctx, x, meta); err != nil {
		if errors.Is(err, errFSTimeout) {
			// V7: as V6. The re-check starts its own call, so it observes the
			// filesystem after the native reads.
			return failed("OBSERVATION_UNAVAILABLE", "workspace identity check did not complete", err)
		}
		x.mu.Lock()
		x.messages = nil
		x.mu.Unlock()
		return failed("IDENTITY_MISMATCH", "workspace changed during observation", err)
	}
	if ctx.Err() != nil || m.ctx.Err() != nil {
		return failed("OBSERVATION_UNAVAILABLE", "native observation canceled or expired", nil)
	}
	m.feedSteps(x, msgs, messageID) // OPENCODE-LIVE (#3089, D250): the steps and the model of the turn, from the history just read; no native call of its own
	// P5: resolve the correlated assistant cwds BEFORE taking run.mu, so a
	// blocked filesystem call never holds the run lock (Snapshot, SessionGuard
	// and discovery would wait on it). A resolution that does not complete is
	// unknown, not a mismatch; a completed one that differs stays a mismatch.
	cwds := map[string]string{}
	for _, msg := range msgs {
		if msg.Info.SessionID != x.native || msg.Info.ParentID != messageID || msg.Info.Role != "assistant" || msg.Info.Path.Cwd == "" {
			continue
		}
		if _, seen := cwds[msg.Info.Path.Cwd]; seen {
			continue
		}
		// Also after the native reads, so it starts its own call (as V7).
		resolved, err := evalSymlinksFresh(ctx, msg.Info.Path.Cwd)
		if errors.Is(err, errFSTimeout) {
			return failed("OBSERVATION_UNAVAILABLE", "correlated assistant workspace check did not complete", err)
		}
		if err != nil {
			resolved = ""
		}
		cwds[msg.Info.Path.Cwd] = resolved
	}
	// ADR-024 S1: the pending count comes from the permission read above; the
	// actionable detail needs the observer's own bounded reads, so it is resolved
	// here, before run.mu is taken. An observer failure only drops the detail.
	pendingN := pendingCount(permissions, x.native)
	var pendingDetail *PendingPermission
	if pendingN > 0 {
		pendingDetail = m.pendingDetail(ctx, x.native, executionID)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.unavailableSince = time.Time{}
	x.setViewLocked(func(v *Execution) { v.UnavailableSince = nil })
	if terminal(x.view.State) {
		return nil
	}
	now := time.Now().UTC()
	x.observationValid = true
	x.messages = nil
	userFound, unfinished := false, false
	var proof *opencode.Message
	var assistants []opencode.Message
	for _, msg := range msgs {
		if msg.Info.SessionID != x.native {
			continue
		}
		if msg.Info.ID == x.view.MessageID && msg.Info.Role == "user" {
			userFound = true
			x.messages = append(x.messages, msg)
		}
		if msg.Info.ParentID != x.view.MessageID || msg.Info.Role != "assistant" {
			continue
		}
		if msg.Info.Path.Cwd != "" {
			if cwd, resolved := cwds[msg.Info.Path.Cwd]; !resolved || cwd == "" || cwd != x.canonicalDirectory {
				x.messages = nil
				x.observationValid = false
				unresolved(x, "IDENTITY_MISMATCH", "correlated assistant workspace differs", now, x.monitorDone)
				if reconciling {
					x.setViewLocked(func(v *Execution) { v.Unresolved.LastCheckedAt = &now })
				}
				m.setLiveness(x, unavailableLiveness(m.clock().UTC(), m.thresholdsObject()))
				x.setViewLocked(func(v *Execution) {
					v.PermissionRejection = nil
					v.PendingPermission, v.PendingPermissionCount, v.PendingPermissionNote = nil, nil, ""
				})
				return Fail("FORBIDDEN", "correlated assistant workspace differs")
			}
		}
		x.messages = append(x.messages, msg)
		assistants = append(assistants, msg)
		if msg.Info.Time.Completed <= 0 {
			unfinished = true
			continue
		}
		if terminalState(msg) != "" && (proof == nil || msg.Info.Time.Completed >= proof.Info.Time.Completed) {
			v := msg
			proof = &v
		}
	}
	status, exists := statuses[x.native]
	pending := false
	for _, p := range permissions {
		if p.SessionID == x.native {
			pending = true
		}
	}
	// ADR-017 option (a): report-only. Computed from the reads above (no extra
	// native call) and assigned only through setLiveness, which never touches
	// state, error, unresolved, ended_at or the guard.
	lnow := m.clock().UTC()
	if !m.noLiveness {
		x.updateRetryMemory(status, exists, lnow)
	}
	liveness := assessLiveness(lnow, m.stallThreshold, livenessEvidence{
		status: status, statusExists: exists, userFound: userFound, assistants: assistants,
		unfinished: unfinished, proof: proof != nil, permissionPending: pending, started: x.view.Started,
		retrySince: x.retrySince,
		toolLong:   m.toolLongThreshold,
		thresholds: *m.thresholdsObject(),
	})
	// ADR-018 (d): report-only, from the reads above plus the in-memory witness.
	// It is assigned only to x.view.PermissionRejection and never consulted for
	// state, error, unresolved, ended_at, the guard or idempotency.
	rejection := m.assessRejection(x, assistants, unfinished, m.clock().UTC())
	x.noteLookLocked(lnow, true, pending || (exists && (status.Type == "busy" || status.Type == "retry")), !exists || status.Type == "idle", liveness.LastNativeProgressAt)
	// Pending/unknown permission state prevents a terminal promotion and admission.
	for _, p := range permissions {
		if p.SessionID == x.native {
			m.setLiveness(x, liveness)
			x.setViewLocked(func(v *Execution) { v.PermissionRejection = nil })
			if x.monitorDone {
				unresolved(x, "MONITOR_EXPIRED", "native permission pending after tracking stopped", now, true)
				x.setViewLocked(func(v *Execution) { v.Unresolved.LastCheckedAt = &now })
			} else {
				x.setViewLocked(func(v *Execution) {
					v.Error = ""
					v.Unresolved = nil
				})
			}
			n := pendingN
			x.setViewLocked(func(v *Execution) {
				v.State = "waiting_for_permission"
				v.PendingPermissionCount = &n
				v.PendingPermission = pendingDetail
				v.PendingPermissionNote = ""
				if pendingDetail == nil {
					v.PendingPermissionNote = PendingNotVerifiedNote
				}
				v.Updated = now
			})
			return nil
		}
	}
	if userFound && !unfinished && proof != nil && (!exists || status.Type == "idle") {
		// A terminal execution carries no liveness or rejection report.
		m.setLiveness(x, nil)
		x.retrySince = time.Time{}
		x.retryAttemptSeen = 0
		x.unavailableSince = time.Time{}
		ended := time.UnixMilli(proof.Info.Time.Completed).UTC()
		x.setViewLocked(func(v *Execution) {
			v.RetryAttemptSince = nil
			v.UnavailableSince = nil
			v.PermissionRejection = nil
			v.State = terminalState(*proof)
			v.Updated = now
			v.Ended = &ended
			v.Unresolved = nil
			v.Error = ""
			if v.State == "failed" {
				v.Error = "UPSTREAM_FAILURE: correlated assistant error (inspect result)"
			}
			if reconciling {
				v.ReconciledAt = &now
			}
		})
		m.mu.Lock()
		if m.busy[x.native] == x.view.ID {
			delete(m.busy, x.native)
		}
		m.mu.Unlock()
		return nil
	}
	m.setLiveness(x, liveness)
	x.setViewLocked(func(v *Execution) { v.PermissionRejection = rejection })
	if x.monitorDone {
		unresolved(x, "MONITOR_EXPIRED", "native terminal evidence remains inconclusive", now, true)
		x.setViewLocked(func(v *Execution) { v.Unresolved.LastCheckedAt = &now })
	} else if !exists || (status.Type != "busy" && status.Type != "retry") {
		// An explicit idle entry without terminal proof is treated exactly like
		// an absent one: never reported as running (#86 finding 3).
		unresolved(x, "OBSERVATION_UNAVAILABLE", "native status absent, idle or unsupported without terminal proof", now, false)
	} else {
		x.setViewLocked(func(v *Execution) {
			v.State = "running"
			v.Error = ""
			v.Unresolved = nil
			v.Updated = now
		})
	}
	return nil
}

// The production client pages: a signature change that made it stop satisfying HistoryPager would silently bring back the
// unpaged read (and #993), so it is a compile error instead.
var _ HistoryPager = (*opencode.Client)(nil)

// HistoryPager is the optional Runner capability to read the native history in bounded pages, newest first. The production
// client has it (the same read as read_session_history).
type HistoryPager interface {
	HistoryPage(ctx context.Context, id string, limit int, before string) ([]opencode.Message, string, error)
}

var (
	// probeHistoryPage is the size of one page of the reconciliation read; probeHistoryMaxPages bounds how far back it walks.
	probeHistoryPage     = 50
	probeHistoryMaxPages = 40
)

// errHistoryDepth is a turn whose user message lies beyond the bounded window: the read is incomplete, so it is unavailable, never
// a guess from the newest pages alone.
var errHistoryDepth = errors.New("the turn's user message is beyond the bounded history window")

// readTurnHistory reads what the reconciliation of one turn needs: the turn's own user message and every message after it.
// A Runner that can page reads the newest pages and stops at the page that holds the user message. The unpaged read downloads the
// whole session in one response, which a long session outgrows (the 8 MiB response cap, the 5 s probe window) while the paged read
// of the same session keeps working (#993). A Runner that cannot page keeps the unpaged read. The result is chronological.
func readTurnHistory(ctx context.Context, r Runner, session, userMessageID string) ([]opencode.Message, error) {
	pager, ok := r.(HistoryPager)
	if !ok {
		return r.History(ctx, session)
	}
	var pages [][]opencode.Message
	before := ""
	limit := probeHistoryPage
	for n := 0; ; n++ {
		page, next, err := pager.HistoryPage(ctx, session, limit, before)
		// OC-UNKNOWN (#3214): a page of messages with big outputs can outgrow the response cap: the same page is read again in half the size (a long turn must not fall out of the window), down to one message.
		shrunk := false
		for errors.Is(err, opencode.ErrResponseTooLarge) && limit > 1 {
			limit /= 2
			shrunk = true
			page, next, err = pager.HistoryPage(ctx, session, limit, before)
		}
		if err != nil {
			return nil, err
		}
		if shrunk { // OC-BIG (#3235): the next page may be read at the larger size again (one big message does not make the whole walk small)
			limit = probeHistoryPage
		}
		pages = append(pages, page)
		if next == "" || holdsUserMessage(page, session, userMessageID) {
			break
		}
		if next == before || n+1 >= probeHistoryMaxPages {
			return nil, errHistoryDepth
		}
		before = next
	}
	var out []opencode.Message
	for i := len(pages) - 1; i >= 0; i-- {
		out = append(out, pages[i]...)
	}
	return out, nil
}

// admissionHistoryPages is how many of the newest pages the admission read scans for an unfinished assistant message.
var admissionHistoryPages = 4

// readAdmissionHistory is the history read of send_prompt admission (#993, R995-FIX-1): the newest admissionHistoryPages pages,
// chronological, for the "unfinished assistant message" check. The unpaged read of a long session fails on the 8 MiB cap, which
// left the session unusable for every later prompt. Messages older than the window are not scanned: a native session cannot be
// idle with an unfinished assistant message that later messages were written after, so the window holds the live state. A Runner
// that cannot page keeps the unpaged read.
func readAdmissionHistory(ctx context.Context, r Runner, session string) ([]opencode.Message, error) {
	pager, ok := r.(HistoryPager)
	if !ok {
		return r.History(ctx, session)
	}
	var out []opencode.Message
	before := ""
	limit := probeHistoryPage
	for n := 0; n < admissionHistoryPages; n++ {
		page, next, err := pager.HistoryPage(ctx, session, limit, before)
		shrunk := false
		for errors.Is(err, opencode.ErrResponseTooLarge) && limit > 1 { // OC-BIG (#3235): as the turn read: half the size, down to one message
			limit /= 2
			shrunk = true
			page, next, err = pager.HistoryPage(ctx, session, limit, before)
		}
		if err != nil {
			return nil, err
		}
		if shrunk {
			limit = probeHistoryPage
		}
		out = append(append([]opencode.Message(nil), page...), out...)
		if next == "" || next == before {
			break
		}
		before = next
	}
	return out, nil
}

func holdsUserMessage(page []opencode.Message, session, id string) bool {
	for _, m := range page {
		if m.Info.SessionID == session && m.Info.ID == id && m.Info.Role == "user" {
			return true
		}
	}
	return false
}

// historyFailureClass names why a history read failed, in closed words, for the one log line of a run.
func historyFailureClass(err error) string {
	var h *opencode.HTTPError
	switch {
	case errors.Is(err, opencode.ErrResponseTooLarge):
		return "response_too_large"
	case errors.Is(err, errHistoryDepth):
		return "beyond_window"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &h):
		return "http_status_" + httpClass(h.Status)
	case errors.Is(err, opencode.ErrTransport):
		return "transport"
	case errors.Is(err, opencode.ErrInvalidResponse):
		return "invalid_response"
	}
	return "other"
}

func httpClass(status int) string {
	switch {
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	}
	return "other" // 1xx, 2xx (never an error) and 3xx
}

// noteHistoryFailure writes one warning per run and failure class (the classes are a closed set of a few words) (no message content, no URL): the unavailable outcome alone
// does not say what the read hit, and a probe repeats every interval.
func (x *run) noteHistoryFailure(executionID string, err error) {
	class := historyFailureClass(err)
	x.mu.Lock()
	seen := x.historyFailuresLogged[class]
	if x.historyFailuresLogged == nil {
		x.historyFailuresLogged = map[string]bool{}
	}
	x.historyFailuresLogged[class] = true
	x.mu.Unlock()
	if !seen && class != "canceled" {
		slog.Warn("native history read failed", "event", "history_read_failed", "execution_id", executionID, "class", class)
	}
}

func terminalState(msg opencode.Message) string {
	if msg.Info.Time.Completed <= 0 {
		return ""
	}
	if len(msg.Info.Error) > 0 && string(msg.Info.Error) != "null" {
		var native struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(msg.Info.Error, &native) != nil || native.Name == "" {
			return ""
		}
		if native.Name == "MessageAbortedError" {
			return "interrupted"
		}
		return "failed"
	}
	if msg.Info.Finish == "stop" || msg.Info.Finish == "end_turn" {
		return "completed"
	}
	return ""
}

func copyMessages(messages []opencode.Message) []opencode.Message {
	out := append([]opencode.Message(nil), messages...)
	for i := range out {
		out[i].Info.Error = append(json.RawMessage(nil), out[i].Info.Error...)
		out[i].Parts = append([]json.RawMessage(nil), out[i].Parts...)
		for j := range out[i].Parts {
			out[i].Parts[j] = append(json.RawMessage(nil), out[i].Parts[j]...)
		}
	}
	return out
}

// keepWhileBusy is the answer of a look that could not read the history while the native status is busy or retry and the monitor is still on: it leaves state, error and unresolved as they are, counts
// the look as "alive" (native says it works: the no-progress bound is not advanced by a read that failed), and writes the liveness block with the closed class of the failure. It returns false (the caller
// fails the look as before) for every other case: the run is terminal, the watching is over, native is idle or absent, or the identity is in doubt (the class is not a read failure).
func (m *Manager) keepWhileBusy(ctx context.Context, x *run, statuses map[string]opencode.Status, err error) bool {
	st, ok := statuses[x.native]
	if !ok || (st.Type != "busy" && st.Type != "retry") {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if terminal(x.view.State) || x.monitorDone || x.view.State == "unknown" || m.ctx.Err() != nil || ctx.Err() != nil {
		return false
	}
	now := m.clock().UTC()
	x.noteLookLocked(now, false, true, false, nil)
	// the block of every failed native read (ADR-017 A2 S3: unavailable_since, HARNESS_UNREACHABLE after the window for a counting class), plus the closed class of this failure
	l := m.nativeFailureLiveness(x, ctx, "OBSERVATION_UNAVAILABLE", err)
	l.LastLookFailed = historyFailureClass(err)
	m.setLiveness(x, l)
	x.setViewLocked(func(v *Execution) { v.Updated = now })
	return true
}
